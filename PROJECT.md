# Syncer

Sincronizador de carpetas local, tipo Dropbox/Drive, en tiempo real.

## Decisiones
- Lenguaje: Go. Plataformas: Windows y Linux.
- Arquitectura: motor (daemon) + interfaz de bandeja como procesos separados,
  comunicados por localhost.
- Versión 1: sincronización unidireccional (origen -> destino).
- Futuro: bidireccional, otros equipos en red, nube.
- Metodología: incrementos pequeños, tests desde el principio, un commit por paso.

## Estructura prevista
- cmd/syncer/        punto de entrada del motor
- internal/scan/     escaneo y comparación de directorios
- internal/copy/     copia segura (fichero temporal + renombrar)
- internal/watch/    vigilancia en tiempo real
- internal/state/    estado persistente (SQLite)

## Hoja de ruta
1. Escaneo y comparación de dos directorios
2. Copia segura
3. Vigilancia en tiempo real con debounce
4. Estado persistente y configuración
5. Servicio en Windows y Linux, con logs
6. Icono de bandeja
7. Red y nube

## Estado actual
Paso 0 completado: entorno preparado.
Paso 1 y 2 completados: escaneo, comparación y copia segura unidireccional por línea de comandos.
Paso 3: vigilancia en tiempo real con debounde.
Paso 4: estado persistente y configuración.
Paso 5: Proceso en Windows, servicio en Linux, con logs.
Paso 6: Icono de bandeja, interfaz web y README.md