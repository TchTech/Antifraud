// Command policy-benchmark evaluates synthetic features with the real policy.
package main

import (
	"antifraud/internal/policy"
	"encoding/json"
	"fmt"
	"os"
	"time"
)

type Event struct {
	EventID       string `json:"eventId"`
	Seconds       int    `json:"seconds"`
	SIMChanged    *bool  `json:"simChanged"`
	Teleportation *bool  `json:"teleportation"`
	Device        string `json:"device"`
	Attestation   string `json:"attestation"`
}

func main() {
	var data struct {
		Sessions []struct {
			Events []Event `json:"events"`
		} `json:"sessions"`
	}
	if err := json.NewDecoder(os.Stdin).Decode(&data); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	for _, s := range data.Sessions {
		for _, e := range s.Events {
			now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(e.Seconds) * time.Second)
			p := policy.Profile{OccurredAt: now, ReceivedAt: now, SIMChanged: e.SIMChanged, Teleportation: e.Teleportation}
			result, reason := policy.Decide(policy.Calculate(p, e.Device, e.Attestation, now))
			if err := enc.Encode(map[string]string{"eventId": e.EventID, "result": result, "reason": reason, "policyVersion": policy.Version}); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
		}
	}
}
