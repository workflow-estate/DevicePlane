package main

import (
	"encoding/json"
	"flag"
	"log"
	"net/url"
	"os"
	"time"

	"github.com/workflow-estate/DevicePlane/internal/agent"
	"github.com/workflow-estate/DevicePlane/internal/client"
	"github.com/workflow-estate/DevicePlane/internal/plane"
)

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func main() {
	scan := flag.Bool("scan", false, "print Linux PCI inventory")
	publish := flag.Bool("publish", false, "register scanned inventory")
	node := flag.String("node", "", "node name for scanning")
	owner := flag.String("owner", "host", "host, hypervisor or guest")
	id := flag.String("sim", "", "simulator device ID")
	fail := flag.Bool("fail-health", false, "simulate verification failure")
	once := flag.Bool("once", false, "poll once and exit")
	flag.Parse()
	if *owner != "host" && *owner != "hypervisor" && *owner != "guest" {
		log.Fatal("invalid owner")
	}
	if *scan && *id == "" {
		devices, err := agent.PCI("/sys/bus/pci/devices", *node, *owner)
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
			result, err := agent.Simulate(*job, *fail)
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
