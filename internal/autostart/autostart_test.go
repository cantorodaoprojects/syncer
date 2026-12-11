package autostart

import "testing"

func TestUnitFile(t *testing.T) {
	got := unitFile("/opt/my dir/syncerd", []string{"-config", "/home/u/c.json"})
	want := "[Unit]\n" +
		"Description=Syncer: sincronizador de carpetas\n\n" +
		"[Service]\n" +
		`ExecStart="/opt/my dir/syncerd" "-config" "/home/u/c.json"` + "\n" +
		"Restart=on-failure\n" +
		"RestartSec=5\n\n" +
		"[Install]\n" +
		"WantedBy=default.target\n"
	if got != want {
		t.Errorf("unidad incorrecta:\n got:\n%s\n want:\n%s", got, want)
	}
}

func TestSystemdQuote(t *testing.T) {
	cases := []struct{ in, want string }{
		{`simple`, `"simple"`},
		{`con espacio`, `"con espacio"`},
		{`con"comillas`, `"con\"comillas"`},
		{`100%`, `"100%%"`},
		{`a\b`, `"a\\b"`},
	}
	for _, c := range cases {
		if got := systemdQuote(c.in); got != c.want {
			t.Errorf("systemdQuote(%q) = %s, quería %s", c.in, got, c.want)
		}
	}
}
