// Comando davprobe: sonda de capacidades de un servidor WebDAV.
//
// Crea una carpeta temporal con nombre único dentro del servidor, hace una
// batería de pruebas (listar, subir, leer, renombrar, ETag, fechas, subidas
// condicionales, caracteres raros, velocidad...) y la borra al terminar.
// Solo toca esa carpeta de pruebas.
//
// Uso (PowerShell):
//
//	$env:DAV_PASSWORD = "tu-contraseña"
//	go run ./cmd/davprobe -url http://127.0.0.1:PUERTO/ -user TU_USUARIO
//
// La contraseña va en una variable de entorno para que no quede en el
// historial de la consola.
package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/xml"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"
)

// ---------------------------------------------------------------- XML

type multistatus struct {
	Responses []response `xml:"response"`
}

type response struct {
	Href      string     `xml:"href"`
	Propstats []propstat `xml:"propstat"`
}

type propstat struct {
	Prop   prop   `xml:"prop"`
	Status string `xml:"status"`
}

type prop struct {
	ResourceType  resourceType `xml:"resourcetype"`
	LastModified  string       `xml:"getlastmodified"`
	ETag          string       `xml:"getetag"`
	ContentLength string       `xml:"getcontentlength"`
}

type resourceType struct {
	Collection *struct{} `xml:"collection"`
}

// entry es lo que nos interesa de cada recurso devuelto por PROPFIND.
type entry struct {
	Href         string // ruta ya decodificada
	IsDir        bool
	LastModified string
	ETag         string
	Size         int64
	HasSize      bool
}

func parseMultistatus(body []byte) ([]entry, error) {
	var ms multistatus
	if err := xml.Unmarshal(body, &ms); err != nil {
		return nil, err
	}
	var out []entry
	for _, r := range ms.Responses {
		e := entry{Href: r.Href}
		if u, err := url.Parse(r.Href); err == nil {
			e.Href = u.Path
		}
		for _, ps := range r.Propstats {
			if !strings.Contains(ps.Status, " 200") {
				continue
			}
			p := ps.Prop
			if p.ResourceType.Collection != nil {
				e.IsDir = true
			}
			if v := strings.TrimSpace(p.LastModified); v != "" {
				e.LastModified = v
			}
			if v := strings.TrimSpace(p.ETag); v != "" {
				e.ETag = v
			}
			if v := strings.TrimSpace(p.ContentLength); v != "" {
				if n, err := strconv.ParseInt(v, 10, 64); err == nil {
					e.Size, e.HasSize = n, true
				}
			}
		}
		out = append(out, e)
	}
	return out, nil
}

const propfindBody = `<?xml version="1.0" encoding="utf-8"?>
<d:propfind xmlns:d="DAV:"><d:prop><d:resourcetype/><d:getlastmodified/><d:getetag/><d:getcontentlength/></d:prop></d:propfind>`

// ---------------------------------------------------------------- HTTP

type client struct {
	base *url.URL
	user string
	pass string
	http *http.Client
}

type reply struct {
	Status  int
	Header  http.Header
	Body    []byte
	Elapsed time.Duration
}

func newClient(rawURL, user, pass string, insecure bool) (*client, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("la URL debe empezar por http:// o https://")
	}
	if u.Host == "" {
		return nil, fmt.Errorf("falta el servidor en la URL")
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""

	tr := http.DefaultTransport.(*http.Transport).Clone()
	if insecure {
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} // solo pruebas locales
	}
	hc := &http.Client{
		Transport: tr,
		Timeout:   5 * time.Minute,
		// No seguimos redirecciones: queremos verlas.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return &client{base: u, user: user, pass: pass, http: hc}, nil
}

// u construye la URL absoluta de una ruta relativa a la base. Los nombres se
// pasan sin codificar; aquí se escapan. Si dir es true, acaba en "/".
func (c *client) u(dir bool, segs ...string) string {
	u := *c.base
	p := strings.TrimRight(u.Path, "/")
	for _, s := range segs {
		p += "/" + s
	}
	if p == "" || dir {
		p += "/"
	}
	u.Path = p
	u.RawPath = ""
	return u.String()
}

func (c *client) do(method, target string, headers map[string]string, body []byte) (*reply, error) {
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, target, rdr)
	if err != nil {
		return nil, err
	}
	if c.user != "" {
		req.SetBasicAuth(c.user, c.pass)
	}
	for k, v := range headers {
		req.Header[k] = []string{v} // sin canonicalizar: se envía tal cual
	}

	start := time.Now()
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	return &reply{Status: resp.StatusCode, Header: resp.Header, Body: data, Elapsed: time.Since(start)}, nil
}

// ---------------------------------------------------------------- informe

const (
	stOK   = "OK"
	stFail = "FALLA"
	stInfo = "INFO"
	stNo   = "NO"
)

func report(status, name, format string, args ...any) {
	fmt.Printf("[%-5s] %s", status, name)
	if format != "" {
		fmt.Printf(": "+format, args...)
	}
	fmt.Println()
}

func ms(d time.Duration) string { return fmt.Sprintf("%d ms", d.Milliseconds()) }

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

func statusOrErr(r *reply, err error) string {
	if err != nil {
		return err.Error()
	}
	if r == nil {
		return "sin respuesta"
	}
	return fmt.Sprintf("HTTP %d", r.Status)
}

func absDiff(a, b int64) int64 {
	if a > b {
		return a - b
	}
	return b - a
}

func is2xx(r *reply, err error) bool { return err == nil && r != nil && r.Status/100 == 2 }

type prober struct {
	c       *client
	caps    map[string]bool
	summary [][2]string
}

func (p *prober) sum(what, value string) { p.summary = append(p.summary, [2]string{what, value}) }

func (p *prober) propfind(target, depth string) ([]entry, *reply, error) {
	r, err := p.c.do("PROPFIND", target, map[string]string{
		"Depth":        depth,
		"Content-Type": "application/xml; charset=utf-8",
	}, []byte(propfindBody))
	if err != nil {
		return nil, nil, err
	}
	if r.Status != 207 {
		return nil, r, fmt.Errorf("HTTP %d (se esperaba 207)", r.Status)
	}
	es, err := parseMultistatus(r.Body)
	if err != nil {
		return nil, r, fmt.Errorf("respuesta XML no válida: %v", err)
	}
	return es, r, nil
}

func (p *prober) etagOf(target string) string {
	es, _, err := p.propfind(target, "0")
	if err != nil || len(es) == 0 {
		return ""
	}
	return es[0].ETag
}

// ---------------------------------------------------------------- pruebas

func run(c *client, bigMiB int, keep bool) int {
	p := &prober{c: c, caps: map[string]bool{}}

	fmt.Printf("Sonda WebDAV sobre %s\n\n", c.base.String())

	// 1. Conexión y autenticación.
	r, err := c.do("OPTIONS", c.u(true), nil, nil)
	if err != nil {
		report(stFail, "Conexión", "%v", err)
		return 1
	}
	switch {
	case r.Status == http.StatusUnauthorized:
		explainUnauthorized(r)
		return 1
	case r.Status >= 300 && r.Status < 400:
		report(stFail, "Conexión", "el servidor redirige (HTTP %d) a %q; usa esa dirección como -url", r.Status, r.Header.Get("Location"))
		return 1
	}
	dav := r.Header.Get("DAV")
	report(stInfo, "OPTIONS", "HTTP %d en %s · DAV: %s · Servidor: %s", r.Status, ms(r.Elapsed), orDash(dav), orDash(r.Header.Get("Server")))
	if allow := r.Header.Get("Allow"); allow != "" {
		report(stInfo, "Métodos permitidos", "%s", allow)
	}
	p.sum("Clases WebDAV anunciadas (DAV:)", orDash(dav))

	// 2. Propiedades de la raíz.
	es, r0, err := p.propfind(c.u(true), "0")
	if err != nil || len(es) == 0 {
		report(stFail, "PROPFIND Depth 0 en la raíz", "%s", statusOrErrMsg(err))
		return 1
	}
	root := es[0]
	report(stOK, "PROPFIND Depth 0 en la raíz", "%s · ETag: %s · fecha: %s", ms(r0.Elapsed), orDash(root.ETag), orDash(root.LastModified))

	// 3. Listado de la raíz.
	if es1, r1, err := p.propfind(c.u(true), "1"); err != nil {
		report(stFail, "Listar la raíz (Depth 1)", "%v", err)
	} else {
		report(stOK, "Listar la raíz (Depth 1)", "%d entradas en %s", max(len(es1)-1, 0), ms(r1.Elapsed))
		p.sum("Latencia de un listado de una carpeta", ms(r1.Elapsed))
	}

	// 4. Carpeta de pruebas.
	rnd := make([]byte, 4)
	if _, err := rand.Read(rnd); err != nil {
		report(stFail, "Aleatorio", "%v", err)
		return 1
	}
	probe := "syncer-probe-" + hex.EncodeToString(rnd)
	r, err = c.do("MKCOL", c.u(true, probe), nil, nil)
	if err != nil || r.Status != 201 {
		report(stFail, "Crear carpeta de pruebas (MKCOL)", "%s", statusOrErr(r, err))
		return 1
	}
	report(stOK, "MKCOL", "carpeta %s creada en %s", probe, ms(r.Elapsed))

	p.tests(probe, bigMiB)

	// 5. Limpieza (solo la carpeta de pruebas).
	if keep {
		report(stInfo, "Limpieza", "se conserva %s (-keep)", probe)
	} else {
		r, err = c.do("DELETE", c.u(true, probe), nil, nil)
		if err != nil || (r.Status != 200 && r.Status != 204) {
			report(stFail, "Limpieza", "no se pudo borrar %s (%s); bórrala a mano", probe, statusOrErr(r, err))
		} else {
			report(stOK, "Limpieza", "carpeta de pruebas borrada (%s)", ms(r.Elapsed))
		}
	}

	p.printSummary()
	return 0
}

func statusOrErrMsg(err error) string {
	if err != nil {
		return err.Error()
	}
	return "respuesta vacía"
}

func explainUnauthorized(r *reply) {
	report(stFail, "Autenticación", "el servidor responde 401")
	joined := strings.Join(r.Header.Values("WWW-Authenticate"), " | ")
	if joined != "" {
		report(stInfo, "Métodos que ofrece", "%s", joined)
	}
	low := strings.ToLower(joined)
	fmt.Println()
	if strings.Contains(low, "digest") && !strings.Contains(low, "basic") {
		fmt.Println("El servidor solo acepta autenticación Digest, que esta sonda no implementa.")
		fmt.Println("En los ajustes WebDAV de Scramble cambia el modo a Basic (si solo escucha en")
		fmt.Println("127.0.0.1 es seguro) y repite la prueba.")
		return
	}
	fmt.Println("Usuario o contraseña incorrectos: revisa -user y la variable DAV_PASSWORD.")
}

func (p *prober) tests(probe string, bigMiB int) {
	c := p.c
	file := func(name string) string { return c.u(false, probe, name) }
	put := func(name, body string) bool {
		r, err := c.do("PUT", file(name), nil, []byte(body))
		return is2xx(r, err)
	}

	// --- Subida, propiedades y lectura.
	r, err := c.do("PUT", file("a.txt"), map[string]string{"Content-Type": "application/octet-stream"}, []byte("hola"))
	if !is2xx(r, err) {
		report(stFail, "PUT", "%s", statusOrErr(r, err))
		return
	}
	report(stOK, "PUT", "archivo pequeño subido en %s (ETag en la respuesta: %s)", ms(r.Elapsed), orDash(r.Header.Get("ETag")))
	p.sum("Latencia de subir un archivo pequeño", ms(r.Elapsed))

	es, _, err := p.propfind(file("a.txt"), "0")
	if err != nil || len(es) == 0 {
		report(stFail, "PROPFIND de un archivo", "%s", statusOrErrMsg(err))
		return
	}
	e1 := es[0]
	if e1.ETag == "" {
		report(stNo, "ETag en archivos", "el servidor no devuelve getetag")
		p.sum("ETag en archivos", "no")
	} else {
		report(stOK, "ETag en archivos", "%s", e1.ETag)
		p.sum("ETag en archivos", "sí")
		p.caps["etag"] = true
	}
	if e1.HasSize && e1.Size == 4 {
		report(stOK, "Tamaño", "getcontentlength correcto (4)")
	} else {
		report(stFail, "Tamaño", "getcontentlength = %d (se esperaba 4; ¿presente? %v)", e1.Size, e1.HasSize)
	}
	report(stInfo, "Fecha que da el servidor", "%s", orDash(e1.LastModified))

	if g, gerr := c.do("GET", file("a.txt"), nil, nil); gerr != nil || g.Status != 200 || string(g.Body) != "hola" {
		report(stFail, "GET", "%s", statusOrErr(g, gerr))
	} else {
		report(stOK, "GET", "contenido correcto en %s", ms(g.Elapsed))
		if h := g.Header.Get("ETag"); h != "" && e1.ETag != "" && h != e1.ETag {
			report(stInfo, "ETag", "la cabecera (%s) no coincide con la propiedad (%s)", h, e1.ETag)
		}
	}

	// --- Subidas condicionales y cambio de ETag.
	if e1.ETag != "" {
		r, err = c.do("PUT", file("a.txt"), map[string]string{"If-Match": `"syncer-probe-no-existe"`}, []byte("mala"))
		switch {
		case err != nil:
			report(stFail, "If-Match con ETag erróneo", "%v", err)
		case r.Status == 412:
			report(stOK, "If-Match con ETag erróneo", "rechazado con 412: protege de sobrescrituras ajenas")
			p.sum("Subida condicional (If-Match)", "sí")
			p.caps["ifmatch"] = true
		case r.Status/100 == 2:
			report(stNo, "If-Match con ETag erróneo", "el servidor lo IGNORÓ y sobrescribió (HTTP %d)", r.Status)
			p.sum("Subida condicional (If-Match)", "no: la ignora")
		default:
			report(stInfo, "If-Match con ETag erróneo", "HTTP %d", r.Status)
			p.sum("Subida condicional (If-Match)", fmt.Sprintf("respuesta rara (HTTP %d)", r.Status))
		}

		cur := p.etagOf(file("a.txt"))
		if cur != "" {
			r, err = c.do("PUT", file("a.txt"), map[string]string{"If-Match": cur}, []byte("hola 2"))
			if !is2xx(r, err) {
				report(stFail, "If-Match con ETag correcto", "%s", statusOrErr(r, err))
			} else {
				report(stOK, "If-Match con ETag correcto", "aceptado")
				if next := p.etagOf(file("a.txt")); next != "" && next != cur {
					report(stOK, "ETag al modificar", "cambia (%s → %s)", cur, next)
					p.sum("El ETag cambia al modificar un archivo", "sí")
					p.caps["etagchanges"] = true
				} else {
					report(stNo, "ETag al modificar", "no cambia: no sirve para detectar cambios")
					p.sum("El ETag cambia al modificar un archivo", "no")
				}
			}
		}
	} else {
		report(stInfo, "If-Match", "omitido: el servidor no da ETag")
		p.sum("Subida condicional (If-Match)", "no probada (sin ETag)")
	}

	// --- Fechas: ¿se conserva la fecha original del archivo?
	const wantMtime = 1700000000 // 2023-11-14 22:13:20 UTC
	r, err = c.do("PUT", file("m.txt"), map[string]string{"X-OC-Mtime": strconv.Itoa(wantMtime)}, []byte("fecha"))
	if !is2xx(r, err) {
		report(stFail, "Subida con X-OC-Mtime", "%s", statusOrErr(r, err))
	} else {
		accepted := r.Header.Get("X-OC-Mtime")
		es, _, err = p.propfind(file("m.txt"), "0")
		if err == nil && len(es) > 0 {
			t, perr := http.ParseTime(es[0].LastModified)
			if perr == nil && absDiff(t.Unix(), wantMtime) <= 1 {
				report(stOK, "Conservar la fecha original (X-OC-Mtime)", "sí (respuesta: %s)", orDash(accepted))
				p.sum("Conservar la fecha del archivo al subir", "sí, con la cabecera X-OC-Mtime")
				p.caps["mtime"] = true
			} else {
				report(stNo, "Conservar la fecha original (X-OC-Mtime)", "la fecha es la del servidor: %s", orDash(es[0].LastModified))
				p.sum("Conservar la fecha del archivo al subir", "no: habrá que guardar la fecha local en la base de datos")
			}
		}
	}

	if put("p.txt", "proppatch") {
		const patch = `<?xml version="1.0" encoding="utf-8"?>
<d:propertyupdate xmlns:d="DAV:"><d:set><d:prop><d:getlastmodified>Sun, 13 Sep 2020 12:26:40 GMT</d:getlastmodified></d:prop></d:set></d:propertyupdate>`
		changed := false
		pr, perr := c.do("PROPPATCH", file("p.txt"), map[string]string{"Content-Type": "application/xml; charset=utf-8"}, []byte(patch))
		if perr == nil && pr.Status == 207 {
			if es, _, err := p.propfind(file("p.txt"), "0"); err == nil && len(es) > 0 {
				if t, e := http.ParseTime(es[0].LastModified); e == nil && absDiff(t.Unix(), 1600000000) <= 1 {
					changed = true
				}
			}
		}
		if changed {
			report(stOK, "Fijar la fecha con PROPPATCH", "sí")
			p.sum("Fijar la fecha con PROPPATCH", "sí")
			p.caps["proppatch"] = true
		} else {
			report(stNo, "Fijar la fecha con PROPPATCH", "no (%s)", statusOrErr(pr, perr))
			p.sum("Fijar la fecha con PROPPATCH", "no")
		}
	}

	// --- Renombrar (para subir a temporal y renombrar al final).
	if put("t.tmp", "contenido") {
		r, err = c.do("MOVE", file("t.tmp"), map[string]string{"Destination": file("t.txt"), "Overwrite": "F"}, nil)
		if err != nil || (r.Status != 201 && r.Status != 204) {
			report(stFail, "MOVE (renombrar)", "%s", statusOrErr(r, err))
			p.sum("Renombrar con MOVE", "no")
		} else {
			g, gerr := c.do("GET", file("t.txt"), nil, nil)
			old, oerr := c.do("GET", file("t.tmp"), nil, nil)
			if gerr == nil && g.Status == 200 && string(g.Body) == "contenido" && oerr == nil && old.Status == 404 {
				report(stOK, "MOVE (renombrar)", "el origen desaparece y el destino aparece (%s)", ms(r.Elapsed))
				p.sum("Renombrar con MOVE (subir a temporal y renombrar)", "sí")
				p.caps["move"] = true
			} else {
				report(stFail, "MOVE (renombrar)", "estado inesperado tras mover")
				p.sum("Renombrar con MOVE", "resultado raro")
			}
		}

		if put("t2.tmp", "otro") {
			r, err = c.do("MOVE", file("t2.tmp"), map[string]string{"Destination": file("t.txt"), "Overwrite": "F"}, nil)
			switch {
			case err != nil:
				report(stFail, "MOVE con Overwrite: F", "%v", err)
			case r.Status == 412 || r.Status == 403:
				report(stOK, "MOVE con Overwrite: F", "rechazado (HTTP %d) al existir el destino", r.Status)
				p.sum("MOVE respeta Overwrite: F", "sí")
				r, err = c.do("MOVE", file("t2.tmp"), map[string]string{"Destination": file("t.txt"), "Overwrite": "T"}, nil)
				if g, gerr := c.do("GET", file("t.txt"), nil, nil); is2xx(r, err) && gerr == nil && string(g.Body) == "otro" {
					report(stOK, "MOVE con Overwrite: T", "reemplaza el destino correctamente")
				} else {
					report(stFail, "MOVE con Overwrite: T", "%s", statusOrErr(r, err))
				}
			default:
				report(stNo, "MOVE con Overwrite: F", "HTTP %d: no respeta Overwrite", r.Status)
				p.sum("MOVE respeta Overwrite: F", "no")
			}
		}
	}

	// --- Nombres con caracteres especiales.
	const odd = "ñandú & café #1 100%.txt"
	if put(odd, "raro") {
		found := false
		if es, _, err := p.propfind(c.u(true, probe), "1"); err == nil {
			for _, e := range es {
				if path.Base(strings.TrimRight(e.Href, "/")) == odd {
					found = true
				}
			}
		}
		g, gerr := c.do("GET", file(odd), nil, nil)
		if found && gerr == nil && g.Status == 200 && string(g.Body) == "raro" {
			report(stOK, "Nombres con acentos, espacios, & # y %", "se guardan, se listan y se leen bien")
			p.sum("Nombres con caracteres especiales", "sí")
		} else {
			report(stFail, "Nombres con acentos, espacios, & # y %", "aparece en el listado: %v; GET: %s", found, statusOrErr(g, gerr))
			p.sum("Nombres con caracteres especiales", "problemas")
		}
	} else {
		report(stFail, "Nombres con caracteres especiales", "el servidor rechazó la subida")
		p.sum("Nombres con caracteres especiales", "rechazados")
	}

	// --- ¿El ETag de una carpeta cambia cuando cambia algo dentro?
	if r, err := c.do("MKCOL", c.u(true, probe, "sub"), nil, nil); err == nil && r.Status == 201 {
		dirA, rootA := p.etagOf(c.u(true, probe)), p.etagOf(c.u(true))
		time.Sleep(1100 * time.Millisecond)
		if r2, err2 := c.do("PUT", c.u(false, probe, "sub", "c.txt"), nil, []byte("x")); is2xx(r2, err2) {
			time.Sleep(300 * time.Millisecond)
			dirB, rootB := p.etagOf(c.u(true, probe)), p.etagOf(c.u(true))
			verdict := func(a, b string) string {
				switch {
				case a == "" || b == "":
					return "no hay ETag de carpeta"
				case a != b:
					return "sí"
				}
				return "no"
			}
			vd, vr := verdict(dirA, dirB), verdict(rootA, rootB)
			report(stInfo, "El ETag de una carpeta cambia si cambia algo dentro", "carpeta padre: %s · raíz: %s", vd, vr)
			p.sum("El ETag de una carpeta cambia si cambia algo dentro", fmt.Sprintf("carpeta padre: %s · raíz: %s", vd, vr))
			p.caps["propagates"] = vd == "sí" && vr == "sí"
		}
	}

	// --- Listado recursivo.
	r, err = c.do("PROPFIND", c.u(true, probe), map[string]string{
		"Depth":        "infinity",
		"Content-Type": "application/xml; charset=utf-8",
	}, []byte(propfindBody))
	switch {
	case err != nil:
		report(stInfo, "Depth: infinity", "%v", err)
	case r.Status == 207:
		n, _ := parseMultistatus(r.Body)
		report(stInfo, "Depth: infinity", "permitido (%d entradas)", len(n))
		p.sum("Listado recursivo de una vez (Depth: infinity)", "sí")
		p.caps["infinity"] = true
	default:
		report(stInfo, "Depth: infinity", "no permitido (HTTP %d): hay que listar carpeta a carpeta", r.Status)
		p.sum("Listado recursivo de una vez (Depth: infinity)", "no")
	}

	// --- Velocidad.
	if bigMiB > 0 {
		data := make([]byte, bigMiB<<20)
		if _, err := rand.Read(data); err != nil {
			report(stFail, "Velocidad", "%v", err)
		} else {
			want := sha256.Sum256(data)
			up, uerr := c.do("PUT", file("big.bin"), nil, data)
			if !is2xx(up, uerr) {
				report(stFail, "Velocidad de subida", "%s", statusOrErr(up, uerr))
			} else {
				rate := float64(bigMiB) / up.Elapsed.Seconds()
				report(stOK, "Velocidad de subida", "%d MiB en %s (%.1f MiB/s)", bigMiB, ms(up.Elapsed), rate)
				p.sum("Velocidad de subida", fmt.Sprintf("%.1f MiB/s", rate))

				down, derr := c.do("GET", file("big.bin"), nil, nil)
				switch {
				case derr != nil || down.Status != 200:
					report(stFail, "Velocidad de descarga", "%s", statusOrErr(down, derr))
				case sha256.Sum256(down.Body) != want:
					report(stFail, "Integridad de la descarga", "el contenido descargado NO coincide con el subido")
				default:
					rate := float64(bigMiB) / down.Elapsed.Seconds()
					report(stOK, "Velocidad de descarga", "%d MiB en %s (%.1f MiB/s) e íntegros", bigMiB, ms(down.Elapsed), rate)
					p.sum("Velocidad de descarga", fmt.Sprintf("%.1f MiB/s", rate))
				}
			}
		}
	}

	// --- Borrado.
	r, err = c.do("DELETE", file("a.txt"), nil, nil)
	if err != nil || (r.Status != 200 && r.Status != 204) {
		report(stFail, "DELETE", "%s", statusOrErr(r, err))
	} else if g, gerr := c.do("GET", file("a.txt"), nil, nil); gerr == nil && g.Status == 404 {
		report(stOK, "DELETE", "borrado y confirmado (404 después)")
	} else {
		report(stFail, "DELETE", "el archivo sigue accesible tras borrarlo")
	}
}

func (p *prober) printSummary() {
	fmt.Println()
	fmt.Println("================ RESUMEN (puedes pegarlo tal cual) ================")
	for _, kv := range p.summary {
		fmt.Printf("  %-58s %s\n", kv[0], kv[1])
	}
	fmt.Println()
	fmt.Println("Lectura:")
	if p.caps["etag"] && p.caps["etagchanges"] {
		fmt.Println("  · Se puede usar el ETag para detectar cambios en el servidor.")
	} else {
		fmt.Println("  · Sin ETag fiable: habrá que comparar por tamaño y por la fecha/huella guardada en la base de datos.")
	}
	if p.caps["ifmatch"] {
		fmt.Println("  · Las subidas se pueden proteger con If-Match para no pisar cambios de otro equipo.")
	} else {
		fmt.Println("  · Sin subidas condicionales: dos equipos subiendo a la vez podrían pisarse.")
	}
	if p.caps["propagates"] {
		fmt.Println("  · Una sola consulta a la raíz basta para saber si hay algo nuevo (consulta periódica barata).")
	} else {
		fmt.Println("  · Para saber si hay cambios habrá que recorrer las carpetas en cada consulta.")
	}
	if p.caps["mtime"] || p.caps["proppatch"] {
		fmt.Println("  · Se puede conservar la fecha original de los archivos.")
	} else {
		fmt.Println("  · La fecha original no se conserva en el servidor: la guardaremos nosotros.")
	}
	if p.caps["move"] {
		fmt.Println("  · Se puede subir a un nombre temporal y renombrar al terminar (subida atómica).")
	}
}

func main() {
	rawURL := flag.String("url", "", "URL base del servidor WebDAV, p. ej. http://127.0.0.1:8080/")
	user := flag.String("user", "", "usuario (la contraseña va en la variable de entorno DAV_PASSWORD)")
	insecure := flag.Bool("insecure", false, "aceptar certificados HTTPS no válidos o autofirmados (solo para pruebas locales)")
	bigMiB := flag.Int("big", 8, "tamaño en MiB del archivo de la prueba de velocidad (0 = omitirla)")
	keep := flag.Bool("keep", false, "no borrar la carpeta de pruebas al terminar")
	flag.Parse()

	if *rawURL == "" {
		fmt.Fprintln(os.Stderr, "uso: davprobe -url URL -user USUARIO   (contraseña en la variable DAV_PASSWORD)")
		flag.PrintDefaults()
		os.Exit(2)
	}
	pass := os.Getenv("DAV_PASSWORD")
	if *user != "" && pass == "" {
		fmt.Fprintln(os.Stderr, "aviso: DAV_PASSWORD está vacía; se probará con contraseña vacía")
	}
	if *insecure {
		fmt.Fprintln(os.Stderr, "aviso: -insecure desactiva la comprobación del certificado HTTPS")
	}

	c, err := newClient(*rawURL, *user, pass, *insecure)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(2)
	}
	os.Exit(run(c, *bigMiB, *keep))
}
