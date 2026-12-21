// Package spike links the libraries under test for the standalone build check.
package spike

import (
	_ "github.com/brianvoe/gofakeit/v7"
	_ "github.com/fsnotify/fsnotify"
	_ "github.com/oasdiff/oasdiff/checker"
	_ "github.com/pb33f/libopenapi"
	_ "github.com/pb33f/libopenapi-validator"
	_ "github.com/pb33f/libopenapi/renderer"
	_ "modernc.org/sqlite"
)
