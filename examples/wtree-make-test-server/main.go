package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
)

func newHandler(instance string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(struct {
			Instance string `json:"instance"`
			Host     string `json:"host"`
			Path     string `json:"path"`
		}{instance, r.Host, r.URL.Path})
	})
}

func validate(port int, name string) error {
	if port < 1 || port > 65535 {
		return errors.New("port must be 1..65535")
	}
	if name == "" {
		return errors.New("name must not be empty")
	}
	return nil
}

func main() {
	port := flag.Int("port", 3001, "loopback port (1..65535)")
	name := flag.String("name", "example", "instance name")
	flag.Parse()

	if err := validate(*port, *name); err != nil {
		log.Fatal(err)
	}

	addr := fmt.Sprintf("127.0.0.1:%d", *port)
	log.Printf("%s listening on http://%s", *name, addr)
	log.Fatal(http.ListenAndServe(addr, newHandler(*name)))
}