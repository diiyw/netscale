// Package dashboard embeds the control service's web frontend.
package dashboard

import (
	"embed"
	"html/template"
)

//go:embed web/activate.html
var files embed.FS

var ActivationPage = template.Must(template.ParseFS(files, "web/activate.html"))
