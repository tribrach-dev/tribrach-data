package parking

import (
	_ "embed"
	"encoding/json"
	"fmt"

	"github.com/tribrach-dev/tribrach-go/manifest"
	"github.com/tribrach-dev/tribrach-go/replay"
)

//go:embed core/parking.vectors.json
var vectorsJSON []byte

// storeHarness replays parking.store.v1: the state is the stored sessions
// and authorizations plus the reply to the last request.
type storeHarness struct {
	st    Store
	reply *Reply
}

type storeState struct {
	Sessions []Session `json:"sessions"`
	Auths    []Auth    `json:"authorizations"`
	Reply    *Reply    `json:"reply"`
}

func (h *storeHarness) Start(state json.RawMessage) error {
	var s storeState
	if err := json.Unmarshal(state, &s); err != nil {
		return err
	}
	h.st, h.reply = Store{Sessions: s.Sessions, Auths: s.Auths}, s.Reply
	return nil
}

func (h *storeHarness) Apply(op replay.Op) error {
	if op.Name != "start" {
		return fmt.Errorf("unknown op %q", op.Name)
	}
	var o struct {
		Zone, Plate, SessionID, Token string
		Minutes, Now                  int64
		Payment                       struct {
			Approve bool
			AuthID  string
		}
	}
	if err := op.Decode(&o); err != nil {
		return err
	}
	reply, st := Persist(Request{o.Zone, o.Plate, o.Minutes, o.Now, o.SessionID, o.Token, o.Payment.Approve, o.Payment.AuthID}, h.st)
	h.st, h.reply = st, &reply
	return nil
}

func (h *storeHarness) State() (any, error) {
	s := storeState{Sessions: h.st.Sessions, Auths: h.st.Auths, Reply: h.reply}
	if s.Sessions == nil {
		s.Sessions = []Session{}
	}
	if s.Auths == nil {
		s.Auths = []Auth{}
	}
	return s, nil
}

// HostReplay replays core's host vectors (parking.store.v1) against
// Persist, one result per case.
func HostReplay() ([]replay.Result, error) {
	v, err := manifest.ParseVectors(vectorsJSON)
	if err != nil {
		return nil, err
	}
	return replay.Check(v, func() replay.Harness { return &storeHarness{} }), nil
}

func hostClaim() Claim {
	c := Claim{Subject: "host replay", Source: "tribrach-go replay of exported/parking.vectors.json against Persist",
		Statement: "The Go store layer gives the same reply and keeps the same sessions and authorizations after every request."}
	results, err := HostReplay()
	if err != nil {
		c.Level, c.Trace = "unknown", []string{err.Error()}
		return c
	}
	c.Scope = fmt.Sprintf("%d cases, parking.store.v1", len(results))
	c.Level = "tested"
	for _, r := range results {
		if r.Outcome != "ok" {
			c.Level = "refuted"
			c.Trace = append(c.Trace, r.String())
		}
	}
	return c
}
