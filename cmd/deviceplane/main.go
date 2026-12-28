package main

import (
	"flag"
	"github.com/workflow-estate/DevicePlane/internal/artifact"
	"github.com/workflow-estate/DevicePlane/internal/client"
	"log"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/workflow-estate/DevicePlane/internal/plane"
)

func main() {
	path := flag.String("state", "deviceplane.json", "local snapshot file")
	host := flag.String("listen-address", "127.0.0.1", "bind address for the unauthenticated API")
	port := flag.String("port", "8080", "API port")
	trust := flag.String("fleet-trust-key", "", "enable mTLS driver fleet with release public key PEM")
	flag.Parse()
	api, err := plane.Open(*path)
	if err != nil {
		log.Fatal(err)
	}
	srv := http.Server{Addr: net.JoinHostPort(*host, *port), Handler: api, ReadTimeout: 10 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second}
	if *trust != "" {
		key, err := artifact.PublicKey(*trust)
		if err != nil {
			log.Fatal(err)
		}
		srv.TLSConfig, err = client.TLS(os.Getenv("DP_CA"), os.Getenv("DP_CERT"), os.Getenv("DP_KEY"), true)
		if err != nil {
			log.Fatal(err)
		}
		srv.Handler, err = api.DriverFleet(key)
		if err != nil {
			log.Fatal(err)
		}
		log.Fatal(srv.ListenAndServeTLS("", ""))
	}
	if os.Getenv("DP_CA") != "" || os.Getenv("DP_CERT") != "" || os.Getenv("DP_KEY") != "" {
		log.Fatal("fleet credentials require -fleet-trust-key")
	}
	log.Print("DevicePlane listening on ", srv.Addr)
	log.Fatal(srv.ListenAndServe())
}
