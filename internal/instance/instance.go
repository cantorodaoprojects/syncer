// Package instance impide que dos copias de syncer vigilen las mismas
// carpetas a la vez.
package instance

import "errors"

// ErrAlreadyRunning indica que otra instancia ya tiene el bloqueo.
var ErrAlreadyRunning = errors.New("ya hay otra instancia en ejecución")

// Acquire(name) intenta adquirir el bloqueo de instancia única "name".
// Si lo consigue devuelve la función que lo libera; si otra instancia lo
// tiene, devuelve ErrAlreadyRunning. El sistema lo libera solo si el proceso
// termina, aunque sea de forma abrupta.
