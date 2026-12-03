package gateway

import (
	"embed"
	"html/template"
	"net/http"
)

// Page contains the values rendered by a gateway error page.
type Page struct {
	Status  string
	Title   string
	Message string
	Hint    string
}

//go:embed 404.html 502.html 503.html styles.css
var assets embed.FS

var cssTemplate template.CSS
var templates *template.Template

func init() {
	css, err := assets.ReadFile("styles.css")
	if err != nil {
		panic(err)
	}
	cssTemplate = template.CSS(css)

	templates = template.Must(template.New("gateway").ParseFS(
		assets,
		"404.html",
		"502.html",
		"503.html",
	))
}

// Render writes a gateway page for the selected HTTP status.
func Render(w http.ResponseWriter, status int, data Page) error {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)

	name := "404.html"
	switch status {
	case http.StatusBadGateway:
		name = "502.html"
	case http.StatusServiceUnavailable:
		name = "503.html"
	}

	view := struct {
		Page
		CSS template.CSS
	}{Page: data, CSS: cssTemplate}
	return templates.ExecuteTemplate(w, name, view)
}
