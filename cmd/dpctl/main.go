package main

import (
	"encoding/json"
	"github.com/workflow-estate/DevicePlane/internal/client"
	"github.com/workflow-estate/DevicePlane/internal/plane"
	"log"
	"os"
)

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func main() {
	args := os.Args[1:]
	if len(args) == 2 && args[0] == "rollout" {
		data, err := os.ReadFile(args[1])
		check(err)
		check(client.Call("rollouts", json.RawMessage(data), nil))
	} else if len(args) != 1 || args[0] != "status" {
		log.Fatal("usage: dpctl status | dpctl rollout PLAN.json")
	}
	var state plane.State
	check(client.Call("state", nil, &state))
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	check(enc.Encode(state))
}
