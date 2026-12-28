package main

import (
	"bytes"
	"encoding/json"
	"log"
	"net/url"
	"os"

	"github.com/workflow-estate/DevicePlane/internal/artifact"
	"github.com/workflow-estate/DevicePlane/internal/client"
	"github.com/workflow-estate/DevicePlane/internal/plane"
	"github.com/workflow-estate/DevicePlane/internal/repository"
	"github.com/workflow-estate/DevicePlane/planner"
)

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func readJSON(path string, dst any) {
	data, err := os.ReadFile(path)
	check(err)
	if !json.Valid(data) {
		log.Fatal("invalid plan JSON")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	check(dec.Decode(dst))
}

func main() {
	args := os.Args[1:]
	if len(args) == 2 && args[0] == "maintenance" {
		var action plane.Maintenance
		readJSON(args[1], &action)
		check(client.Fleet("maintenance", action, nil))
		return
	}
	if len(args) == 2 && args[0] == "prepare" {
		var g plane.Goal
		readJSON(args[1], &g)
		var state plane.State
		var catalog map[string]repository.Entry
		check(client.Fleet("state", nil, &state))
		check(client.Fleet("catalog", nil, &catalog))
		p, err := plane.Prepare(g, state, catalog)
		check(err)
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		check(enc.Encode(p))
		return
	}
	if len(args) == 1 && args[0] == "catalog" {
		var catalog json.RawMessage
		check(client.Fleet("catalog", nil, &catalog))
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		check(enc.Encode(catalog))
		return
	}
	if len(args) == 2 && (args[0] == "approve" || args[0] == "revoke") {
		check(client.Fleet(args[0]+"?release="+url.QueryEscape(args[1]), struct{}{}, nil))
		return
	}
	if len(args) == 2 && args[0] == "plan" {
		var req planner.Request
		readJSON(args[1], &req)
		result, err := planner.Build(req)
		check(err)
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		check(enc.Encode(result))
		return
	}
	if len(args) == 3 && args[0] == "sign" {
		var plan plane.Plan
		readJSON(args[1], &plan)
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
		log.Fatal("usage: dpctl prepare GOAL.json | dpctl maintenance ACTION.json | dpctl catalog | dpctl approve ID | dpctl revoke ID | dpctl status | dpctl plan HOST.json | dpctl rollout PLAN.json | dpctl sign PLAN.json PRIVATE.pem")
	}
	var state plane.State
	check(client.Call("state", nil, &state))
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	check(enc.Encode(state))
}
