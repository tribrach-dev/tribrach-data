package postgres

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5"
)

// This file classifies DDL statements by what PostgreSQL does when it runs
// them: the locks it takes, whether it rewrites or scans the table, whether
// it may run in a transaction block, and what a failure leaves behind. It
// says nothing about the data's rules; those are core's proofs. Facts come
// from PostgreSQL's documentation (ALTER TABLE, CREATE INDEX, "Explicit
// Locking") for the majors in Majors, and risk_test.go checks the locks and
// rewrites against a real server. A statement it doesn't recognise is
// classified unknown, never safe.

// Majors are the PostgreSQL major versions the catalog describes.
var Majors = []int{13, 14, 15, 16, 17}

// Lock modes, weakest first (PostgreSQL's table-level lock modes).
const (
	AccessShare          = "ACCESS SHARE"
	RowShare             = "ROW SHARE"
	RowExclusive         = "ROW EXCLUSIVE"
	ShareUpdateExclusive = "SHARE UPDATE EXCLUSIVE"
	Share                = "SHARE"
	ShareRowExclusive    = "SHARE ROW EXCLUSIVE"
	Exclusive            = "EXCLUSIVE"
	AccessExclusive      = "ACCESS EXCLUSIVE"
)

var lockOrder = []string{AccessShare, RowShare, RowExclusive, ShareUpdateExclusive, Share, ShareRowExclusive, Exclusive, AccessExclusive}

// blocksWrites: the mode conflicts with ROW EXCLUSIVE, which INSERT, UPDATE
// and DELETE take. blocksReads: it conflicts with ACCESS SHARE (SELECT).
func blocksWrites(mode string) bool {
	return slices.Index(lockOrder, mode) >= slices.Index(lockOrder, Share)
}
func blocksReads(mode string) bool { return mode == AccessExclusive }

// A Lock is a lock a statement takes on a table.
type Lock struct {
	Table string `json:"table"`
	Mode  string `json:"mode"`
}

// Work a statement does on a table's rows.
const (
	None = "none"
	// Scan reads every row (to validate a constraint or build an index).
	Scan = "scan"
	// Rewrite writes a new copy of the table and its indexes.
	Rewrite = "rewrite"
	// RewriteUnlessCoercible: a type change rewrites unless the new type is
	// binary coercible from the old one, which the statement alone doesn't
	// say.
	RewriteUnlessCoercible = "rewrite unless binary coercible"
	// RewriteIfVolatile: a default that calls a function rewrites the
	// table when the function is volatile, which the catalog can't tell.
	RewriteIfVolatile = "rewrite if the default is volatile"
)

// A Finding is what one statement does.
type Finding struct {
	SQL string `json:"sql"`
	// Operation is the catalog entry, or empty when the statement isn't
	// one the catalog knows.
	Operation string `json:"operation,omitempty"`
	Major     int    `json:"major"`
	Locks     []Lock `json:"locks,omitempty"`
	Work      string `json:"work,omitempty"`
	// InTransaction says whether it may run inside a transaction block.
	InTransaction bool `json:"inTransaction"`
	// Residue is what a failure part way leaves behind, if anything.
	Residue string   `json:"residue,omitempty"`
	Notes   []string `json:"notes,omitempty"`
	// Docs names the PostgreSQL documentation page the facts come from.
	Docs string `json:"docs,omitempty"`
	// Unknown says why the statement couldn't be classified.
	Unknown string `json:"unknown,omitempty"`
}

// Known reports whether the catalog classified the statement.
func (f Finding) Known() bool { return f.Unknown == "" }

// Strongest is the strongest lock the statement takes.
func (f Finding) Strongest() string {
	best := ""
	for _, l := range f.Locks {
		if slices.Index(lockOrder, l.Mode) > slices.Index(lockOrder, best) {
			best = l.Mode
		}
	}
	return best
}

// Blocking reports whether the statement holds a lock that blocks the
// application's writes (or reads) for as long as it scans or rewrites.
func (f Finding) Blocking() bool {
	return f.Known() && (f.Work == Scan || f.Work == Rewrite) && blocksWrites(f.Strongest())
}

// Verdict is the evidence level of the claim "this statement can run while
// the application serves traffic": refuted when it blocks traffic for a
// scan or rewrite, assumed when it only does so briefly (and the lock
// queue, lock_timeout and long transactions are the deployment's to
// manage), unknown when the statement isn't classified.
func (f Finding) Verdict() string {
	switch {
	case !f.Known():
		return "unknown"
	case f.Blocking():
		return "refuted"
	case f.Work == RewriteUnlessCoercible || f.Work == RewriteIfVolatile:
		return "unknown"
	}
	return "assumed"
}

// Lines is the finding as text, one fact per line.
func (f Finding) Lines() []string {
	if !f.Known() {
		return []string{"unknown: " + f.Unknown}
	}
	var out []string
	for _, l := range f.Locks {
		what := "doesn't block reads or writes"
		switch {
		case blocksReads(l.Mode):
			what = "blocks reads and writes"
		case blocksWrites(l.Mode):
			what = "blocks writes"
		}
		out = append(out, fmt.Sprintf("lock: %s on %s (%s)", l.Mode, l.Table, what))
	}
	out = append(out, "work: "+f.Work)
	if !f.InTransaction {
		out = append(out, "can't run inside a transaction block")
	}
	if f.Residue != "" {
		out = append(out, "on failure: "+f.Residue)
	}
	out = append(out, f.Notes...)
	return out
}

const lockQueue = "while it waits for its lock, every later query on the table waits behind it: set lock_timeout and retry"

// Classify classifies one statement for a PostgreSQL major version.
func Classify(sql string, major int) Finding {
	f := Finding{SQL: strings.TrimSpace(sql), Major: major, InTransaction: true}
	if !slices.Contains(Majors, major) {
		f.Unknown = fmt.Sprintf("PostgreSQL %d isn't in the catalog (%v)", major, Majors)
		return f
	}
	ts := tokens(sql)
	m := matcher{ts: ts}
	switch {
	case m.words("CREATE", "TABLE"):
		classifyCreateTable(&f, &m)
	case m.words("CREATE", "UNIQUE", "INDEX") || m.words("CREATE", "INDEX"):
		classifyCreateIndex(&f, &m)
	case m.words("DROP", "INDEX"):
		concurrently := m.word("CONCURRENTLY")
		m.word("IF")
		m.word("EXISTS")
		idx := m.name()
		f.Docs = "sql-dropindex"
		if concurrently {
			f.Operation, f.InTransaction = "drop-index.concurrently", false
			f.Locks = []Lock{{idx + " (its table)", ShareUpdateExclusive}}
			f.Notes = append(f.Notes, "waits for transactions using the index to finish")
		} else {
			f.Operation = "drop-index"
			f.Locks = []Lock{{idx + " (its table)", AccessExclusive}}
			f.Notes = append(f.Notes, lockQueue)
		}
		f.Work = None
	case m.words("DROP", "TABLE"):
		m.word("IF")
		m.word("EXISTS")
		f.Operation, f.Docs, f.Work = "drop-table", "sql-droptable", None
		f.Locks = []Lock{{m.name(), AccessExclusive}}
		f.Notes = append(f.Notes, lockQueue)
	case m.words("ALTER", "TABLE"):
		classifyAlterTable(&f, &m)
	default:
		f.Unknown = "not a statement the catalog describes"
	}
	if f.Known() && !m.done() && f.Unknown == "" {
		// A statement with more than the catalog reads is not classified
		// as if the rest weren't there.
		if rest := m.rest(); rest != "" {
			f = Finding{SQL: f.SQL, Major: major, InTransaction: true, Unknown: "unrecognised text: " + rest}
		}
	}
	return f
}

func classifyCreateTable(f *Finding, m *matcher) {
	m.word("IF")
	m.word("NOT")
	m.word("EXISTS")
	t := m.name()
	f.Operation, f.Docs, f.Work = "create-table", "sql-createtable", None
	f.Locks = []Lock{{t, AccessExclusive}}
	for _, ref := range m.referenced() {
		f.Locks = append(f.Locks, Lock{ref, ShareRowExclusive})
		f.Notes = append(f.Notes, "a foreign key locks "+ref+" against writes until the transaction ends")
	}
	m.skipAll()
}

func classifyCreateIndex(f *Finding, m *matcher) {
	concurrently := m.word("CONCURRENTLY")
	if m.word("IF") {
		m.word("NOT")
		m.word("EXISTS")
	}
	if !m.peek("ON") {
		m.name()
	}
	if !m.word("ON") {
		f.Unknown = "CREATE INDEX without ON"
		return
	}
	m.word("ONLY")
	t := m.name()
	f.Docs, f.Work = "sql-createindex", Scan
	if concurrently {
		f.Operation, f.InTransaction = "create-index.concurrently", false
		f.Locks = []Lock{{t, ShareUpdateExclusive}}
		f.Residue = "an INVALID index that stays until dropped: DROP INDEX CONCURRENTLY, then build it again"
		f.Notes = append(f.Notes, "scans the table twice and waits for every transaction that could use the index")
	} else {
		f.Operation = "create-index"
		f.Locks = []Lock{{t, Share}}
	}
	m.skipAll()
}

func classifyAlterTable(f *Finding, m *matcher) {
	if m.word("IF") {
		m.word("EXISTS")
	}
	m.word("ONLY")
	t := m.name()
	f.Docs = "sql-altertable"
	actions := m.actions()
	if len(actions) == 0 {
		f.Unknown = "ALTER TABLE without an action"
		return
	}
	work := None
	var ops []string
	locks := map[string]string{}
	add := func(table, mode string) {
		if slices.Index(lockOrder, mode) > slices.Index(lockOrder, locks[table]) {
			locks[table] = mode
		}
	}
	for _, a := range actions {
		op, mode, w, notes, unknown := alterAction(a, f.Major)
		if unknown != "" {
			f.Unknown = unknown
			return
		}
		ops = append(ops, op)
		add(t, mode)
		for _, ref := range (&matcher{ts: a}).referenced() {
			add(ref, ShareRowExclusive)
		}
		if rank(w) > rank(work) {
			work = w
		}
		for _, n := range notes {
			if !slices.Contains(f.Notes, n) {
				f.Notes = append(f.Notes, n)
			}
		}
	}
	f.Operation = "alter-table." + strings.Join(ops, "+")
	f.Work = work
	f.Locks = []Lock{{t, locks[t]}}
	for tb, mode := range locks {
		if tb != t {
			f.Locks = append(f.Locks, Lock{tb, mode})
		}
	}
	slices.SortStableFunc(f.Locks[1:], func(a, b Lock) int { return strings.Compare(a.Table, b.Table) })
	if locks[t] == AccessExclusive && !slices.Contains(f.Notes, lockQueue) {
		f.Notes = append(f.Notes, lockQueue)
	}
}

func rank(w string) int {
	return slices.Index([]string{None, Scan, RewriteIfVolatile, RewriteUnlessCoercible, Rewrite}, w)
}

// volatile names functions whose results differ per row, so a default
// using them is computed for every existing row.
var volatile = []string{"RANDOM", "CLOCK_TIMESTAMP", "TIMEOFDAY", "NEXTVAL", "GEN_RANDOM_UUID", "UUID_GENERATE_V1", "UUID_GENERATE_V4", "SETSEED"}

// alterAction classifies one ALTER TABLE action.
func alterAction(a []token, major int) (op, mode, work string, notes []string, unknown string) {
	m := matcher{ts: a}
	up := upperWords(a)
	has := func(w string) bool { return slices.Contains(up, w) }
	notValid := has("NOT") && has("VALID")
	isConstraint := m.peek("ADD") && len(a) > 1 && slices.Contains([]string{"CONSTRAINT", "CHECK", "UNIQUE", "PRIMARY", "FOREIGN"}, a[1].upper())
	switch {
	case m.peek("ADD") && !isConstraint:
		m.word("ADD")
		m.word("COLUMN")
		if m.word("IF") {
			m.word("NOT")
			m.word("EXISTS")
		}
		m.name()
		rest := m.ts[m.i:]
		work = None
		switch {
		case has("GENERATED") && has("STORED"):
			work = Rewrite
			notes = append(notes, "a stored generated column is computed for every row")
		case has("GENERATED") && has("IDENTITY"), has("SERIAL"), has("BIGSERIAL"), has("SMALLSERIAL"):
			work = Rewrite
			notes = append(notes, "an identity or serial column takes a sequence value for every row")
		case has("DEFAULT") && slices.ContainsFunc(up, func(w string) bool { return slices.Contains(volatile, w) }):
			work = Rewrite
			notes = append(notes, "a volatile default is computed for every row")
		case has("DEFAULT") && hasCall(rest):
			work = RewriteIfVolatile
			notes = append(notes, "a default calling a function rewrites the table if the function is volatile; check it")
		case has("DEFAULT"):
			notes = append(notes, "a constant default is stored once, not written to every row")
		}
		if has("NOT") && has("NULL") && !has("DEFAULT") {
			notes = append(notes, "NOT NULL without a default fails on a table with rows")
		}
		return "add-column", AccessExclusive, work, notes, ""
	case m.words("DROP", "CONSTRAINT"):
		return "drop-constraint", AccessExclusive, None, nil, ""
	case m.peek("DROP"):
		notes = append(notes, "the column is hidden, not removed; its space comes back as rows are rewritten")
		return "drop-column", AccessExclusive, None, notes, ""
	case m.peek("ALTER"):
		m.word("ALTER")
		m.word("COLUMN")
		m.name()
		switch {
		case m.words("SET", "DATA", "TYPE") || m.word("TYPE"):
			notes = append(notes, "indexes on the column are rebuilt")
			return "alter-column-type", AccessExclusive, RewriteUnlessCoercible, notes, ""
		case m.words("SET", "NOT", "NULL"):
			notes = append(notes, "scans the table to check for nulls")
			if major >= 12 {
				notes = append(notes, "skips the scan when a valid CHECK (col IS NOT NULL) exists: add one NOT VALID, VALIDATE it, then SET NOT NULL")
			}
			return "set-not-null", AccessExclusive, Scan, notes, ""
		case m.words("DROP", "NOT", "NULL"):
			return "drop-not-null", AccessExclusive, None, nil, ""
		case m.words("SET", "DEFAULT"), m.words("DROP", "DEFAULT"):
			notes = append(notes, "only rows written later get the new default")
			return "set-default", AccessExclusive, None, notes, ""
		}
		return "", "", "", nil, "an ALTER COLUMN action the catalog doesn't describe: " + joinTokens(a)
	case m.words("VALIDATE", "CONSTRAINT"):
		notes = append(notes, "scans the table without blocking reads or writes (a foreign key also takes ROW SHARE on the referenced table)")
		return "validate-constraint", ShareUpdateExclusive, Scan, notes, ""
	case m.peek("RENAME"):
		return "rename", AccessExclusive, None, nil, ""
	case isConstraint:
		m.word("ADD")
		if m.word("CONSTRAINT") {
			m.name()
		}
		switch {
		case m.peek("CHECK") && notValid:
			notes = append(notes, "existing rows aren't checked: VALIDATE CONSTRAINT later checks them without blocking writes")
			return "add-check.not-valid", AccessExclusive, None, notes, ""
		case m.peek("CHECK"):
			notes = append(notes, "checks every row while holding the lock; add it NOT VALID, then VALIDATE CONSTRAINT")
			return "add-check", AccessExclusive, Scan, notes, ""
		case m.peek("FOREIGN") && notValid:
			notes = append(notes, "existing rows aren't checked: VALIDATE CONSTRAINT later checks them without blocking writes")
			return "add-foreign-key.not-valid", ShareRowExclusive, None, notes, ""
		case m.peek("FOREIGN"):
			notes = append(notes, "checks every row while blocking writes to both tables; add it NOT VALID, then VALIDATE CONSTRAINT")
			return "add-foreign-key", ShareRowExclusive, Scan, notes, ""
		case m.peek("UNIQUE"), m.peek("PRIMARY"):
			kind := "add-unique"
			if m.peek("PRIMARY") {
				kind = "add-primary-key"
			}
			if has("USING") {
				notes = append(notes, "uses an index built beforehand (CREATE UNIQUE INDEX CONCURRENTLY)")
				if kind == "add-primary-key" {
					notes = append(notes, "a primary key also sets NOT NULL on its columns, which scans the table if they allow nulls")
				}
				return kind + ".using-index", AccessExclusive, None, notes, ""
			}
			notes = append(notes, "builds the index while blocking reads and writes; build it with CREATE UNIQUE INDEX CONCURRENTLY, then ADD CONSTRAINT ... USING INDEX")
			return kind, AccessExclusive, Scan, notes, ""
		}
	}
	return "", "", "", nil, "an ALTER TABLE action the catalog doesn't describe: " + joinTokens(a)
}

func hasCall(ts []token) bool {
	for i := 1; i < len(ts); i++ {
		if ts[i].text == "(" && ts[i-1].kind == word {
			return true
		}
	}
	return false
}

// SplitStatements splits SQL text on semicolons outside quotes, comments
// and parentheses. Dollar-quoted text is kept whole.
func SplitStatements(sql string) []string {
	var out []string
	var b strings.Builder
	depth := 0
	rs := []rune(sql)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case r == '\'' || r == '"':
			j := i + 1
			for j < len(rs) && !(rs[j] == r && (j+1 >= len(rs) || rs[j+1] != r)) {
				if rs[j] == r {
					j++
				}
				j++
			}
			b.WriteString(string(rs[i:min(j+1, len(rs))]))
			i = j
			continue
		case r == '-' && i+1 < len(rs) && rs[i+1] == '-':
			for i < len(rs) && rs[i] != '\n' {
				i++
			}
			b.WriteRune('\n')
			continue
		case r == '$':
			j := i + 1
			for j < len(rs) && (rs[j] == '_' || unicode.IsLetter(rs[j]) || unicode.IsDigit(rs[j])) {
				j++
			}
			if j < len(rs) && rs[j] == '$' {
				tag := string(rs[i : j+1])
				end := strings.Index(string(rs[j+1:]), tag)
				if end >= 0 {
					stop := j + 1 + len([]rune(string(rs[j+1:])[:end])) + len([]rune(tag))
					b.WriteString(string(rs[i:stop]))
					i = stop - 1
					continue
				}
			}
		case r == '(':
			depth++
		case r == ')':
			depth--
		case r == ';' && depth == 0:
			if s := strings.TrimSpace(b.String()); s != "" {
				out = append(out, s)
			}
			b.Reset()
			continue
		}
		b.WriteRune(r)
	}
	if s := strings.TrimSpace(b.String()); s != "" {
		out = append(out, s)
	}
	return out
}

// ClassifyAll classifies every statement in SQL text, in order. It
// follows one pattern across statements: SET NOT NULL skips its scan when
// an earlier statement made a CHECK (col IS NOT NULL) valid (added without
// NOT VALID, or validated later), as PostgreSQL 12 and later do.
func ClassifyAll(sql string, major int) []Finding {
	var out []Finding
	type check struct{ table, col string }
	named := map[string]check{}
	valid := map[check]string{}
	for _, s := range SplitStatements(sql) {
		f := Classify(s, major)
		m := matcher{ts: tokens(s)}
		if f.Known() && m.words("ALTER", "TABLE") {
			if m.word("IF") {
				m.word("EXISTS")
			}
			m.word("ONLY")
			table := m.name()
			for _, a := range m.actions() {
				am := matcher{ts: a}
				switch {
				case am.words("ADD", "CONSTRAINT"):
					name := am.name()
					if am.word("CHECK") && am.sym("(") {
						col := am.name()
						if am.words("IS", "NOT", "NULL") && am.sym(")") {
							named[name] = check{table, col}
							if !am.words("NOT", "VALID") {
								valid[check{table, col}] = name
							}
						}
					}
				case am.words("VALIDATE", "CONSTRAINT"):
					if c, ok := named[am.name()]; ok {
						valid[c] = am.ts[2].text
					}
				case am.peek("ALTER"):
					am.word("ALTER")
					am.word("COLUMN")
					col := am.name()
					if am.words("SET", "NOT", "NULL") && major >= 12 && f.Operation == "alter-table.set-not-null" {
						if name, ok := valid[check{table, col}]; ok {
							f.Work = None
							f.Notes = []string{"skips the scan: CHECK " + name + " already proves " + col + " has no nulls", lockQueue}
						}
					}
				}
			}
		}
		out = append(out, f)
	}
	return out
}

/* A small tokenizer: words (keywords and bare identifiers), quoted
identifiers, strings, numbers and punctuation. */

const (
	word = iota
	quoted
	str
	punct
)

type token struct {
	kind int
	text string
}

func (t token) upper() string {
	if t.kind == word {
		return strings.ToUpper(t.text)
	}
	return ""
}

func tokens(sql string) []token {
	var out []token
	rs := []rune(sql)
	for i := 0; i < len(rs); {
		r := rs[i]
		switch {
		case unicode.IsSpace(r):
			i++
		case r == '-' && i+1 < len(rs) && rs[i+1] == '-':
			for i < len(rs) && rs[i] != '\n' {
				i++
			}
		case r == '"' || r == '\'':
			j := i + 1
			var b strings.Builder
			for j < len(rs) {
				if rs[j] == r {
					if j+1 < len(rs) && rs[j+1] == r {
						b.WriteRune(r)
						j += 2
						continue
					}
					break
				}
				b.WriteRune(rs[j])
				j++
			}
			k := quoted
			if r == '\'' {
				k = str
			}
			out = append(out, token{k, b.String()})
			i = j + 1
		case unicode.IsLetter(r) || r == '_':
			j := i
			for j < len(rs) && (unicode.IsLetter(rs[j]) || unicode.IsDigit(rs[j]) || rs[j] == '_' || rs[j] == '$') {
				j++
			}
			out = append(out, token{word, string(rs[i:j])})
			i = j
		default:
			out = append(out, token{punct, string(r)})
			i++
		}
	}
	return out
}

func upperWords(ts []token) []string {
	var out []string
	for _, t := range ts {
		if t.kind == word {
			out = append(out, t.upper())
		}
	}
	return out
}

func joinTokens(ts []token) string {
	var parts []string
	for _, t := range ts {
		switch t.kind {
		case quoted:
			parts = append(parts, Ident(t.text))
		case str:
			parts = append(parts, Lit(t.text))
		default:
			parts = append(parts, t.text)
		}
	}
	return strings.Join(parts, " ")
}

type matcher struct {
	ts []token
	i  int
}

func (m *matcher) done() bool { return m.i >= len(m.ts) }

func (m *matcher) peek(w string) bool { return m.i < len(m.ts) && m.ts[m.i].upper() == w }

func (m *matcher) peekAny(ws ...string) bool {
	return slices.ContainsFunc(ws, m.peek)
}

func (m *matcher) word(w string) bool {
	if m.peek(w) {
		m.i++
		return true
	}
	return false
}

// sym matches one punctuation character.
func (m *matcher) sym(c string) bool {
	if m.i < len(m.ts) && m.ts[m.i].kind == punct && m.ts[m.i].text == c {
		m.i++
		return true
	}
	return false
}

// words matches a sequence of words, or nothing.
func (m *matcher) words(ws ...string) bool {
	for k, w := range ws {
		if m.i+k >= len(m.ts) || m.ts[m.i+k].upper() != w {
			return false
		}
	}
	m.i += len(ws)
	return true
}

// name reads a possibly qualified name.
func (m *matcher) name() string {
	var parts []string
	for m.i < len(m.ts) && (m.ts[m.i].kind == word || m.ts[m.i].kind == quoted) {
		parts = append(parts, m.ts[m.i].text)
		m.i++
		if m.i < len(m.ts) && m.ts[m.i].text == "." {
			m.i++
			continue
		}
		break
	}
	return strings.Join(parts, ".")
}

func (m *matcher) rest() string { return joinTokens(m.ts[m.i:]) }

func (m *matcher) skipAll() { m.i = len(m.ts) }

// referenced lists the tables after REFERENCES in the rest of the tokens.
func (m *matcher) referenced() []string {
	var out []string
	for k := m.i; k < len(m.ts); k++ {
		if m.ts[k].upper() == "REFERENCES" {
			sub := matcher{ts: m.ts, i: k + 1}
			if n := sub.name(); n != "" && !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
	}
	return out
}

// actions splits the rest into ALTER TABLE actions at top-level commas.
func (m *matcher) actions() [][]token {
	var out [][]token
	depth, start := 0, m.i
	for k := m.i; k < len(m.ts); k++ {
		switch m.ts[k].text {
		case "(":
			depth++
		case ")":
			depth--
		case ",":
			if depth == 0 && m.ts[k].kind == punct {
				out = append(out, m.ts[start:k])
				start = k + 1
			}
		}
	}
	if start < len(m.ts) {
		out = append(out, m.ts[start:])
	}
	m.skipAll()
	return out
}

// A Residue is an index a failed CREATE INDEX CONCURRENTLY (or REINDEX
// CONCURRENTLY) left behind: invalid, still updated by every write, never
// used by queries.
type Residue struct {
	Schema string `json:"schema"`
	Index  string `json:"index"`
	Table  string `json:"table"`
}

func (r Residue) String() string {
	return fmt.Sprintf("TRD0601 index %s.%s on %s is INVALID: a concurrent build failed part way; Lean: none (a store fact); fix: DROP INDEX CONCURRENTLY %s.%s, then build it again",
		Ident(r.Schema), Ident(r.Index), r.Table, Ident(r.Schema), Ident(r.Index))
}

// InvalidIndexes lists invalid indexes in a schema ("" for every schema
// but PostgreSQL's own).
func InvalidIndexes(ctx context.Context, conn Conn, schema string) ([]Residue, error) {
	rows, err := conn.Query(ctx, `SELECT n.nspname, ic.relname, tc.relname
		FROM pg_index i
		JOIN pg_class ic ON ic.oid = i.indexrelid
		JOIN pg_class tc ON tc.oid = i.indrelid
		JOIN pg_namespace n ON n.oid = ic.relnamespace
		WHERE NOT i.indisvalid AND ($1 = '' OR n.nspname = $1)
		  AND n.nspname NOT IN ('pg_catalog', 'information_schema')
		ORDER BY 1, 2`, schema)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Residue, error) {
		var x Residue
		err := r.Scan(&x.Schema, &x.Index, &x.Table)
		return x, err
	})
}

// A RiskClaim is one tribrach.evidence.v1 claim about a statement.
type RiskClaim struct {
	Subject   string   `json:"subject"`
	Statement string   `json:"statement"`
	Level     string   `json:"level"`
	Source    string   `json:"source"`
	Trace     []string `json:"trace,omitempty"`
}

// RiskClaims turns findings into claims that each statement can run while
// the application serves traffic: refuted when it blocks traffic for a
// scan or rewrite, assumed when it only locks briefly (and so rests on
// the deployment: lock_timeout, no long transactions), unknown when the
// catalog can't say. Never proved or tested: the facts are PostgreSQL's
// documented behaviour, which risk_test.go checks on one server.
func RiskClaims(fs []Finding) []RiskClaim {
	var out []RiskClaim
	for i, f := range fs {
		sql := f.SQL
		if r := []rune(sql); len(r) > 80 {
			sql = string(r[:77]) + "..."
		}
		src := fmt.Sprintf("tribrach-data DDL catalog for PostgreSQL %d", f.Major)
		if f.Docs != "" {
			src += fmt.Sprintf(" (https://www.postgresql.org/docs/%d/%s.html)", f.Major, f.Docs)
		}
		out = append(out, RiskClaim{
			Subject:   fmt.Sprintf("statement %d", i+1),
			Statement: "Runs while the application serves traffic: " + sql,
			Level:     f.Verdict(),
			Source:    src,
			Trace:     f.Lines(),
		})
	}
	return out
}
