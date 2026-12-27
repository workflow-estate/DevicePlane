package main

import (
	"flag"
	"log"
	"net"
	"net/http"
	"time"

	"github.com/workflow-estate/DevicePlane/internal/plane"
)

func main() {
	path := flag.String("state", "deviceplane.json", "local snapshot file")
	host := flag.String("listen-address", "127.0.0.1", "bind address for the unauthenticated API")
	port := flag.String("port", "8080", "API port")
	flag.Parse()
	api, err := plane.Open(*path)
	if err != nil {
		log.Fatal(err)
	}
	srv := http.Server{Addr: net.JoinHostPort(*host, *port), Handler: api, ReadTimeout: 10 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second}
	log.Print("DevicePlane listening on ", srv.Addr)
	log.Fatal(srv.ListenAndServe())
}
