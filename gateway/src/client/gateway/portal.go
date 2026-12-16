package main

import (
	"embed"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/netbirdio/netbird/route"
)

//go:embed web/*
var web embed.FS

func portalHandler(host string, read func() status, choose func(route.NetID) error) http.Handler {
	mux := http.NewServeMux()
	for _, file := range []string{"index.html", "portal.css", "portal.js"} {
		path := "/" + file
		if file == "index.html" {
			path = "/{$}"
		}
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
			http.ServeFileFS(w, r, web, "web/"+file)
		})
	}
	state := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(read())
	}
	mux.HandleFunc("GET /api/status", state)
	mux.HandleFunc("POST /api/exit", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != "https://"+host || r.Header.Get("Content-Type") != "application/json" || r.Header.Get("X-NetBird-Portal") != "1" {
			http.Error(w, "invalid origin", http.StatusForbidden)
			return
		}
		var q struct {
			ID route.NetID `json:"id"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&q); err != nil || q.ID == "" || dec.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid selection", http.StatusBadRequest)
			return
		}
		if err := choose(q.ID); err != nil {
			http.Error(w, "exit unavailable", http.StatusConflict)
			return
		}
		state(w, r)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		if !strings.EqualFold(r.Host, host) && !strings.EqualFold(r.Host, host+":443") {
			http.Error(w, "wrong host", http.StatusMisdirectedRequest)
			return
		}
		mux.ServeHTTP(w, r)
	})
}
