package main

import (
	"flag"
	"github.com/workflow-estate/DevicePlane/internal/plane"
	"log"
	"net/http"
	"time"
)

func main() {
	path := flag.String("state", "deviceplane.json", "local snapshot file")
	port := flag.String("port", "8080", "loopback port")
	flag.Parse()
	api, err := plane.Open(*path)
	if err != nil {
		log.Fatal(err)
	}
	srv := http.Server{Addr: "127.0.0.1:" + *port, Handler: api, ReadTimeout: 10 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second}
	log.Print("DevicePlane listening on ", srv.Addr)
	log.Fatal(srv.ListenAndServe())
}
