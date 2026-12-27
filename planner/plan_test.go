package planner

import (
	"reflect"
	"testing"

	"github.com/workflow-estate/DevicePlane/sdk"
)

var start = sdk.Pair{Firmware: "1", Driver: "1"}
var middle = sdk.Pair{Firmware: "1", Driver: "2"}
var end = sdk.Pair{Firmware: "2", Driver: "2"}

func edge(a, b sdk.Pair, mode string) sdk.Transition {
	return sdk.Transition{From: a, To: b, Activation: mode}
}
func device(id string, after ...string) Device {
	return Device{ID: id, Model: "test", From: start, To: end, After: after, Transitions: []sdk.Transition{edge(start, middle, "live"), edge(middle, end, "host-reboot")}}
}
func build(t *testing.T, devices ...Device) Plan {
	t.Helper()
	p, err := Build(Request{Host: "host", Devices: devices})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSharedBootAndDependencyBarrier(t *testing.T) {
	ds := []Device{device("b", "a"), device("c"), device("a"), device("d", "a", "c")}
	p := build(t, ds...)
	if p.HostReboots != 2 || len(p.Rounds) != 2 {
		t.Fatal(p)
	}
	for i, ids := range [][]string{{"a", "c"}, {"b", "d"}} {
		r := p.Rounds[i]
		if len(r.Sequential) != 2 || len(r.RebootGroup) != 2 {
			t.Fatal(p)
		}
		for j, id := range ids {
			if r.Sequential[j].Device != id || r.Sequential[j].Component != "driver" || r.RebootGroup[j].Device != id || r.RebootGroup[j].Component != "firmware" {
				t.Fatal(p)
			}
		}
	}
	if !reflect.DeepEqual(p, build(t, ds...)) {
		t.Fatal("unstable schedule")
	}
}

func TestBridgeAndCost(t *testing.T) {
	d := device("nic")
	bridge := sdk.Pair{Firmware: "1", Driver: "bridge"}
	d.Transitions = []sdk.Transition{
		edge(start, end, "joint-reboot"),
		edge(start, middle, "device-reset"),
		edge(start, bridge, "live"), edge(bridge, start, "live"),
		edge(bridge, middle, "live"), edge(middle, end, "live"),
	}
	p := build(t, d)
	if p.HostReboots != 0 || p.DeviceResets != 0 || len(p.Rounds[0].Sequential) != 3 || p.Rounds[0].Sequential[0].To != bridge {
		t.Fatal(p)
	}
	d.Transitions = d.Transitions[:1]
	p = build(t, d)
	if p.HostReboots != 1 || p.Rounds[0].RebootGroup[0].Component != "both" {
		t.Fatal(p)
	}
}

func TestNoOp(t *testing.T) {
	d := device("same")
	d.To = d.From
	d.Transitions = nil
	if p := build(t, d); len(p.Rounds) != 0 {
		t.Fatal(p)
	}
}

func TestInvalidPlans(t *testing.T) {
	for _, bad := range []string{"cycle", "missing", "duplicate", "reverse", "disconnected", "implicit-joint", "partial-joint", "activation", "empty"} {
		t.Run(bad, func(t *testing.T) {
			a, b := device("a"), device("b", "a")
			switch bad {
			case "cycle":
				a.After = []string{"b"}
			case "missing":
				b.After = []string{"c"}
			case "duplicate":
				b.ID = "a"
			case "reverse":
				b.From, b.To = b.To, b.From
			case "disconnected":
				b.Transitions = b.Transitions[:1]
			case "implicit-joint":
				b.Transitions = []sdk.Transition{edge(start, end, "host-reboot")}
			case "partial-joint":
				b.Transitions[0].Activation = "joint-reboot"
			case "activation":
				b.Transitions[0].Activation = "automatic"
			case "empty":
				a.Model = ""
			}
			p, err := Build(Request{Host: "host", Devices: []Device{a, b}})
			if err == nil || len(p.Rounds) > 0 {
				t.Fatal(p, err)
			}
		})
	}
}

func TestRepeatedRebootAndLivePrerequisite(t *testing.T) {
	a, b := device("a"), device("b", "a")
	a.Transitions[0].Activation = "host-reboot"
	b.Transitions[0].Activation = "device-reset"
	b.Transitions[1].Activation = "live"
	p := build(t, b, a)
	if p.HostReboots != 2 || p.DeviceResets != 1 || len(p.Rounds) != 3 || len(p.Rounds[2].Sequential) != 2 {
		t.Fatal(p)
	}
}
