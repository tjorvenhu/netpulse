package main

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tjorvenhu/netpulse/backend/internal/bus"
	"github.com/tjorvenhu/netpulse/backend/internal/intelligence"
	"github.com/tjorvenhu/netpulse/backend/internal/intelligence/anomaly"
	"github.com/tjorvenhu/netpulse/backend/internal/nodes"
	"github.com/tjorvenhu/netpulse/backend/internal/notify"
)

func TestPlatformProblem(t *testing.T) {
	at := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	id := uuid.MustParse("01938f5e-0000-7000-8000-000000000001")
	msg := func(subject string, v any) bus.Message {
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return bus.Message{Subject: subject, Data: data}
	}
	cases := []struct {
		name   string
		msg    bus.Message
		wantID string
	}{
		{"mass offline", msg(bus.NodeSubject(bus.NodeEventMassOffline), nodes.MassOfflineEvent{At: at, Lost: 40, PreviouslyOnline: 100, Share: 0.4, WindowSec: 120}),
			"platform.problem:mass_offline:1796378400"},
		{"node offline is no problem", msg(bus.NodeSubject("offline"), map[string]string{"id": "x"}), ""},
		{"platform anomaly opened", msg(intelligence.SubjectAnomaly, intelligence.AnomalyEvent{Action: "opened", ID: id, Kind: anomaly.KindMeasurementInfrastructure, Severity: "minor", DetectedAt: at}),
			"platform.problem:anomaly:" + id.String()},
		{"platform anomaly closed", msg(intelligence.SubjectAnomaly, intelligence.AnomalyEvent{Action: "closed", ID: id, Kind: anomaly.KindMeasurementInfrastructure}), ""},
		{"other anomaly", msg(intelligence.SubjectAnomaly, intelligence.AnomalyEvent{Action: "opened", ID: id, Kind: "latency"}), ""},
		{"broken payload", bus.Message{Subject: bus.NodeSubject(bus.NodeEventMassOffline), Data: []byte("{")}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ev, ok := platformProblem(c.msg)
			if ok != (c.wantID != "") {
				t.Fatalf("ok = %v", ok)
			}
			if !ok {
				return
			}
			if ev.ID != c.wantID || ev.Type != notify.EventPlatformProblem || ev.Problem == nil || ev.Problem.Title == "" || !ev.At.Equal(at) {
				t.Fatalf("event %+v", ev)
			}
		})
	}
}
