package main

import (
	"context"
	"encoding/json"
	"flag"
	"log"
	"net/url"
	"os"
	"time"

	"github.com/workflow-estate/DevicePlane/internal/agent"
	"github.com/workflow-estate/DevicePlane/internal/artifact"
	"github.com/workflow-estate/DevicePlane/internal/client"
	"github.com/workflow-estate/DevicePlane/internal/plane"
)

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "lifecycle" {
		check(lifecycle(os.Args[2:]))
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "fleet-driver" {
		check(fleetDriver(os.Args[2:]))
		return
	}
	if len(os.Args) > 1 && (os.Args[1] == "journal" || os.Args[1] == "recover") {
		check(recoveryCommand(os.Args[1], os.Args[2:]))
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "firmware" {
		check(firmwareCommand(os.Args[2:]))
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "driver" {
		check(driver(os.Args[2:]))
		return
	}
	scan := flag.Bool("scan", false, "print Linux PCI inventory")
	publish := flag.Bool("publish", false, "register scanned inventory")
	node := flag.String("node", "", "node name for scanning")
	owner := flag.String("owner", "host", "host, hypervisor or guest")
	id := flag.String("sim", "", "simulator device ID")
	fail := flag.Bool("fail-health", false, "simulate verification failure")
	once := flag.Bool("once", false, "poll once and exit")
	trust := flag.String("trust-key", "", "Ed25519 public key PEM, requires signed bundles")
	cacheDir := flag.String("cache", ".deviceplane-cache", "private artifact cache directory")
	flag.Parse()
	ctx := context.Background()
	registry, err := agent.Builtins("/sys/bus/pci/devices", *fail)
	check(err)
	if *owner != "host" && *owner != "hypervisor" && *owner != "guest" {
		log.Fatal("invalid owner")
	}
	if *scan && *id == "" {
		scanner, err := registry.Discovery("pci")
		check(err)
		devices, err := scanner.Discover(ctx, *node, *owner)
		check(err)
		if *publish {
			for _, d := range devices {
				check(client.Call("devices", d, nil))
			}
		}
		check(json.NewEncoder(os.Stdout).Encode(devices))
		return
	}
	if *id == "" || *scan || *publish {
		log.Fatal("choose -scan -node NAME [-publish] or -sim ID")
	}
	var cache *artifact.Cache
	if *trust != "" {
		key, err := artifact.PublicKey(*trust)
		check(err)
		cache = &artifact.Cache{Dir: *cacheDir, Key: key}
	}
	d := plane.Device{ID: *id, Model: "demo-nic", Owner: *owner, Provider: "sim", Current: plane.Pair{Firmware: "1", Driver: "1"}}
	var state plane.State
	check(client.Call("state", nil, &state))
	if old, ok := state.Devices[*id]; ok {
		if old.Provider != "sim" || old.Owner != *owner || old.Model != d.Model {
			log.Fatal("device identity conflict")
		}
	} else {
		check(client.Call("devices", d, nil))
	}
	for {
		var job *plane.Job
		check(client.Call("job?id="+url.QueryEscape(*id), nil, &job))
		if job != nil {
			if job.Device.ID != *id || job.Device.Owner != *owner {
				log.Fatal("job identity mismatch")
			}
			result, err := agent.ExecuteWithCache(ctx, registry, *job, cache)
			check(err)
			check(client.Call("results", result, nil))
			check(json.NewEncoder(os.Stdout).Encode(result))
		}
		if *once {
			return
		}
		time.Sleep(time.Second)
	}
}
