package main

import (
	"bytes"
	"encoding/json"
	"log"
	"os"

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
	args := os.Args[1:]
	if len(args) == 3 && args[0] == "sign" {
		data, err := os.ReadFile(args[1])
		check(err)
		if !json.Valid(data) {
			log.Fatal("invalid plan JSON")
		}
		var plan plane.Plan
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		check(dec.Decode(&plan))
		check(artifact.Sign(&plan.Bundle, args[2]))
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		check(enc.Encode(plan))
		return
	}
	if len(args) == 2 && args[0] == "rollout" {
		data, err := os.ReadFile(args[1])
		check(err)
		check(client.Call("rollouts", json.RawMessage(data), nil))
	} else if len(args) != 1 || args[0] != "status" {
		log.Fatal("usage: dpctl status | dpctl rollout PLAN.json | dpctl sign PLAN.json PRIVATE.pem")
	}
	var state plane.State
	check(client.Call("state", nil, &state))
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	check(enc.Encode(state))
}
