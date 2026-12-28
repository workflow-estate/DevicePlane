package main

import (
	"context"
	"encoding/json"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/workflow-estate/DevicePlane/internal/artifact"
	"github.com/workflow-estate/DevicePlane/internal/client"
	"github.com/workflow-estate/DevicePlane/internal/plane"
	"github.com/workflow-estate/DevicePlane/internal/repository"
)

func main() {
	path := flag.String("state", "deviceplane.json", "local snapshot file")
	host := flag.String("listen-address", "127.0.0.1", "bind address for the unauthenticated API")
	port := flag.String("port", "8080", "API port")
	trust := flag.String("fleet-trust-key", "", "enable mTLS driver fleet with release public key PEM")
	config := flag.String("repositories", "", "repository manager JSON (requires fleet mTLS)")
	sim := flag.Bool("simulate", false, "run only the development simulator and inventory API")
	flag.Parse()
	if *sim && (*trust != "" || *config != "") {
		log.Fatal("-simulate cannot use fleet or repository settings")
	}
	if !*sim && (*config == "" || *trust == "") {
		log.Fatal("require -repositories and -fleet-trust-key (use -simulate only for development)")
	}
	api, err := plane.Open(*path)
	if err != nil {
		log.Fatal(err)
	}
	srv := http.Server{Addr: net.JoinHostPort(*host, *port), Handler: api, ReadTimeout: 10 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second}
	if !*sim {
		key, err := artifact.PublicKey(*trust)
		if err != nil {
			log.Fatal(err)
		}
		srv.TLSConfig, err = client.TLS(os.Getenv("DP_CA"), os.Getenv("DP_CERT"), os.Getenv("DP_KEY"), true)
		if err != nil {
			log.Fatal(err)
		}

		data, e := os.ReadFile(*config)
		if e != nil {
			log.Fatal(e)
		}
		var cfg repository.Config
		if e = json.Unmarshal(data, &cfg); e != nil {
			log.Fatal(e)
		}
		manager, e := repository.Open(cfg, key)
		if e != nil {
			log.Fatal(e)
		}
		srv.Handler, err = api.ManagedFleet(key, manager)
		if err != nil {
			log.Fatal(err)
		}
		go manager.Run(context.Background())
		log.Fatal(srv.ListenAndServeTLS("", ""))
	}
	if os.Getenv("DP_CA") != "" || os.Getenv("DP_CERT") != "" || os.Getenv("DP_KEY") != "" {
		log.Fatal("fleet credentials require -fleet-trust-key")
	}
	log.Print("DevicePlane listening on ", srv.Addr)
	log.Fatal(srv.ListenAndServe())
}
