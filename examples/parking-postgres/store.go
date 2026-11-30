package parking

// The store layer that core's Parking.Store.persist models: start a
// session and write it down with its authorization, refusing an id that is
// already stored. Store is the application's view of the two tables;
// Persist is linked to the Lean definition, so go vet with tribrach-go
// checks it stays pure and that its stamp is the model's, and
// TestStoreMatchesModel replays core/parking.vectors.json against it.

// A Session is a stored parking session. Instants are Unix seconds and
// amounts are in cents.
type Session struct {
	ID        string `json:"id"`
	Zone      string `json:"zone"`
	Plate     string `json:"plate"`
	StartsAt  int64  `json:"startsAt"`
	ExpiresAt int64  `json:"expiresAt"`
	Charged   int64  `json:"charged"`
	Currency  string `json:"currency"`
	Auth      string `json:"auth"`
}

// An Auth is a stored payment authorization.
type Auth struct {
	ID       string `json:"id"`
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
}

// Store holds the stored sessions and authorizations, in insertion order.
type Store struct {
	Sessions []Session `json:"sessions"`
	Auths    []Auth    `json:"authorizations"`
}

// A Request is a start request with what the server knows: the time, the
// session id it would give, the token on file, and how payments answers.
type Request struct {
	Zone      string
	Plate     string
	Minutes   int64
	Now       int64
	SessionID string
	Token     string
	Approve   bool
	AuthID    string
}

// A Started reply says the session was started and stored.
type Started struct {
	SessionID string `json:"sessionId"`
	StartsAt  int64  `json:"startsAt"`
	ExpiresAt int64  `json:"expiresAt"`
	Charged   int64  `json:"charged"`
}

// A Reply is either Started or Rejected with a reason.
type Reply struct {
	Started  *Started `json:"started,omitempty"`
	Rejected *string  `json:"rejected,omitempty"`
}

const maxAmount = 20000

// rate is a zone's charge per 15 minutes, in cents.
//
//tribrach:pure
func rate(zone string) (int64, bool) {
	switch zone {
	case "A1":
		return 125, true
	case "B2":
		return 75, true
	case "C3":
		return 50, true
	}
	return 0, false
}

// authorize is payments' answer for amount in CAD: an authorization id, or
// the reason it declined.
//
//tribrach:pure
func authorize(req Request, amount int64) (string, string) {
	if amount < 1 || amount > maxAmount {
		return "", "amount or currency not accepted"
	}
	if !req.Approve {
		return "", "card declined"
	}
	return req.AuthID, ""
}

//tribrach:pure
func rejected(why string) Reply { return Reply{Rejected: &why} }

// Persist starts a session and stores it with its authorization. A
// rejected request stores nothing.
//
//tribrach:link Parking.Store.persist
//tribrach:stamp 2001763dacb568d7
func Persist(req Request, st Store) (Reply, Store) {
	r, ok := rate(req.Zone)
	if !ok {
		return rejected("unknown zone"), st
	}
	amount := r * (req.Minutes / 15)
	auth, why := authorize(req, amount)
	if why != "" {
		return rejected(why), st
	}
	for _, s := range st.Sessions {
		if s.ID == req.SessionID {
			return rejected("already recorded"), st
		}
	}
	for _, a := range st.Auths {
		if a.ID == auth {
			return rejected("already recorded"), st
		}
	}
	next := Store{
		Sessions: append(append([]Session{}, st.Sessions...), Session{req.SessionID, req.Zone, req.Plate,
			req.Now, req.Now + 60*req.Minutes, amount, "CAD", auth}),
		Auths: append(append([]Auth{}, st.Auths...), Auth{auth, amount, "CAD"}),
	}
	return Reply{Started: &Started{req.SessionID, req.Now, req.Now + 60*req.Minutes, amount}}, next
}
