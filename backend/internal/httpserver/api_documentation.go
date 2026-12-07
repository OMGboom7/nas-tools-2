package httpserver

import (
	_ "embed"
	"net/http"
	"os"
)

// Original public REST specification, including parameter locations and types.
//
//go:embed swagger.json
var apiSpecification []byte

func registerAPIDocumentation(mux *http.ServeMux, frontendDist string) {
	mux.HandleFunc("GET /api/v1/swagger.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Write(apiSpecification)
	})
	mux.HandleFunc("GET /api/v1/{$}", func(w http.ResponseWriter, r *http.Request) {
		if frontendDist == "" {
			http.Redirect(w, r, "/api/v1/swagger.json", http.StatusTemporaryRedirect)
			return
		}
		http.ServeFileFS(w, r, os.DirFS(frontendDist), "api-docs.html")
	})
}
