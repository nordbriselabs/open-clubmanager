package engine

import (
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
)

// The tests of this file cover a change of which a segment that counts holds only
// the rest a final erasure had left, while a later void one holds all of it
// (issue #750): its clock alone does not tell that the others have it.

// restCounts brings d to the point where only the rest of its correction of the
// membership years is in a segment that counts (2), and the whole change in
// segment 3, which the next change of branch makes void. In between, b's final
// erasure took the years and stopped counting. a then lets d only read
// members.core; nobody has synced since. backup is d's from before the change.
func restCounts(t *testing.T) (s *branchClub, member, backup string) {
	t.Helper()
	s, member = sentChange(t, false, func(s *branchClub, member string) {
		backup = s.d.backupOf()
		s.d.adjust(member, 7)
	}, nil)
	syncAll(s.d, s.a, s.b)
	s.role(s.c, acl.RoleBoard)
	s.role(s.d, acl.RoleSecretary)
	s.b.erase(member, "Musterfrau")
	s.b.sync()
	if s.d.receive(); s.d.count(`SELECT COUNT(*) FROM sync_outbox WHERE taken_back = 2`) != 1 {
		t.Fatalf("the erasure left no rest: %s", s.d.takenBack())
	}
	if rep := s.d.sync(); rep.Written != 1 {
		t.Fatalf("%d segments with the rest written", rep.Written)
	}
	// a has not seen the erasure, so its revocation leaves it out.
	if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	s.c.refresh()
	v, err := s.c.club.ChangeRole(ctx, s.c.dev.ID, acl.RoleBoard)
	if err != nil {
		t.Fatal(err)
	}
	s.d.sync() // completes the change, and the next one sends it
	if rep := s.d.sync(); rep.Written != 1 || s.d.count(`SELECT COUNT(*) FROM sync_outbox`) != 0 {
		t.Fatalf("%d segments with the whole change written, outbox %s", rep.Written, s.d.takenBack())
	}
	if n := s.d.count(`SELECT COUNT(*) FROM sync_history a JOIN sync_history b ON b.device_id = a.device_id AND b.hlc = a.hlc WHERE a.device_id = ?
		AND a.seq = 2 AND json_type(a.op, '$.set.years_adjust') IS NULL AND b.seq = 3 AND json_extract(b.op, '$.set.years_adjust') = 7`, s.d.dev.ID); n != 1 {
		t.Fatalf("own history: %s", s.d.rows(`SELECT seq, op FROM sync_history WHERE device_id = ?`, s.d.dev.ID))
	}
	s.choose([]*acl.Version{v}, func() (*acl.Version, error) { return s.a.lowerRole(s.d, acl.RoleCoach), nil })
	return s, member, backup
}

// The whole change goes back into the outbox and reaches everybody, also if d
// knows its segments only from the files. If the row is erased again, and that
// counts, the change stays without the erased value.
func TestSettleKnownOnlyWithAllColumns(t *testing.T) {
	openPurgeGate(t)
	for name, c := range map[string]struct{ restored, erased bool }{
		"history holds it": {}, "restored": {restored: true}, "erased again": {erased: true}, "restored, erased again": {true, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, member, backup := restCounts(t)
			nodes := []*node{s.d, s.a, s.c}
			if c.restored {
				s.d.mustRestore(backup)
			}
			if c.erased {
				s.a.erase(member, "Musterfrau")
				s.a.sync()
				s.d.receive() // applied before d settles its stream
			}
			syncAll(nodes...)
			if got := s.a.voids(s.d, core); got != "1-1 no_write,3-3 no_write" {
				t.Fatalf("void segments %q", got)
			}
			if !s.d.settled() {
				t.Error("not settled")
			}
			want := 1
			if c.erased {
				want = 0
			}
			waits := `SELECT COUNT(*) FROM sync_outbox WHERE taken_from = 1 AND json_extract(op, '$.set.years_adjust') = 7`
			if n := s.d.count(waits); n != want || s.d.count(`SELECT COUNT(*) FROM sync_outbox`) != 1 {
				t.Errorf("outbox: %s", s.d.takenBack())
			}
			s.role(s.d, acl.RoleSecretary)
			syncAll(nodes...)
			syncAll(nodes...)

			wantCount(t, want, nodes, hasYears, member, 7)
			wantCount(t, want, nodes, `SELECT COUNT(*) FROM sync_history WHERE json_extract(op, '$.set.years_adjust') = 7`)
			if n := s.d.count(`SELECT COUNT(*) FROM sync_outbox WHERE taken_back != ?`, replica.OutboxEmpty); n != 0 {
				t.Errorf("unsent: %s", s.d.takenBack())
			}
			converged(t, nil, nodes...)
			if rep := s.d.sync(); rep.Written != 0 {
				t.Errorf("%d segments written again", rep.Written)
			}
		})
	}
}

// The segment with the rest was void when d settled its stream and counts again, while
// its changes are not back in the history yet. No database was restored, and d had once
// erased the row itself, in a void segment or with an erasure that has nothing to do with
// this change. The whole change in the void segment is not lost then.
func TestSettleKnownRestCountsAgain(t *testing.T) {
	openPurgeGate(t)
	for name, sent := range map[string]int{"erasure in a void segment": 1, "erasure never sent": 0} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, member, _ := restCounts(t)
			s.d.exec(`INSERT INTO sync_undone_purges (tbl, pk, hlc, scope, own, sent) SELECT tbl, pk, 'earlier', scope, 1, ?
				FROM sync_history WHERE device_id = ? AND seq = 2 GROUP BY tbl, pk`, sent, s.d.dev.ID)
			s.d.exec(`DELETE FROM sync_history WHERE device_id = ? AND seq = 2`, s.d.dev.ID)
			nodes := []*node{s.d, s.a, s.c}
			syncAll(nodes...)
			s.role(s.d, acl.RoleSecretary)
			syncAll(nodes...)
			syncAll(nodes...)
			wantCount(t, 1, nodes, hasYears, member, 7)
			converged(t, nil, nodes...)
		})
	}
}

// What takeBack makes of the whole change in the void segment 3, by what is known
// of it: the rest in segment 2, void or not, and an entry that waits already. No
// key opens the void segments now, so the history alone tells what they hold.
func TestTakeBackByColumns(t *testing.T) {
	s, _, _ := restCounts(t)
	s.d.refresh()
	entry := func(taken int, from uint64) *outboxEntry { return &outboxEntry{taken: taken, from: from} }
	var raw string
	if err := s.d.conn.QueryRowContext(ctx, `SELECT op FROM sync_history WHERE device_id = ? AND seq = 3`, s.d.dev.ID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	whole, err := decodeOp(raw)
	if err != nil {
		t.Fatal(err)
	}
	rest := whole
	rest.Set = map[string]any{"created_at": whole.Set["created_at"]}
	rollback := errors.New("rollback")

	for name, c := range map[string]struct {
		voids []uint64
		// waits is the entry of the outbox before, with the rest, or with full set
		// the whole change.
		waits *outboxEntry
		full  bool
		// file: only the file holds segment 3. own: d had erased the row itself, by a
		// note from before migration 61.
		file, own bool
		// inVoid and unsent: as own, but the note tells that a void segment held the
		// erasure, or that it was never sent and took the years from this change.
		inVoid, unsent bool
		// restored: the history lacks segment 2 with the rest, as after a restore.
		restored bool
		// want is the entry after it, with the whole change, or, if unsent, the rest. It
		// is nil if what was there stays.
		want *outboxEntry
	}{
		"restored, erasure in a void segment":      {voids: []uint64{3}, restored: true, inVoid: true, want: entry(replica.OutboxTakenBack, 3)},
		"only the file, erasure in a void segment": {voids: []uint64{3}, file: true, inVoid: true, want: entry(replica.OutboxTakenBack, 3)},
		"rest counts, erasure unsent":              {voids: []uint64{3}, unsent: true},
		"restored, erasure unsent":                 {voids: []uint64{3}, restored: true, unsent: true},
		"only the file, erasure unsent":            {voids: []uint64{3}, file: true, unsent: true},
		"rest void too, erasure unsent":            {voids: []uint64{2, 3}, unsent: true, want: entry(replica.OutboxOwn, 0)},
		"only the file, rest void, erasure unsent": {voids: []uint64{2, 3}, file: true, unsent: true, want: entry(replica.OutboxOwn, 0)},
		"rest waits, erasure unsent":               {voids: []uint64{2, 3}, waits: entry(replica.OutboxOwn, 0), unsent: true},
		"rest waits reduced, erasure unsent":       {voids: []uint64{2, 3}, waits: entry(replica.OutboxReduced, 1), unsent: true},
		"rest counts":                              {voids: []uint64{3}, want: entry(replica.OutboxTakenBack, 3)},
		"rest void too":                            {voids: []uint64{2, 3}, want: entry(replica.OutboxTakenBack, 3)},
		"rest waits unmarked":                      {voids: []uint64{2, 3}, waits: entry(replica.OutboxOwn, 0), want: entry(replica.OutboxTakenBack, 3)},
		"rest waits reduced":                       {voids: []uint64{2, 3}, waits: entry(replica.OutboxReduced, 1), want: entry(replica.OutboxReduced, 1)},
		"whole change waits":                       {voids: []uint64{2, 3}, waits: entry(replica.OutboxOwn, 0), full: true},
		"only the file has it":                     {voids: []uint64{3}, file: true, want: entry(replica.OutboxTakenBack, 3)},
		"only the file, erased by d":               {voids: []uint64{3}, file: true, own: true},
		"rest waits, erased by d":                  {voids: []uint64{3}, file: true, own: true, waits: entry(replica.OutboxOwn, 0)},
		"history has it, erased by d":              {voids: []uint64{3}, own: true, want: entry(replica.OutboxTakenBack, 3)},
		"restored":                                 {voids: []uint64{3}, restored: true, want: entry(replica.OutboxTakenBack, 3)},
		"restored, erased by d":                    {voids: []uint64{3}, restored: true, own: true},
		"rest waits taken back":                    {voids: []uint64{2, 3}, waits: entry(replica.OutboxTakenBack, 2), want: entry(replica.OutboxTakenBack, 3)},
		"rest waits, only file has it":             {voids: []uint64{3}, file: true, waits: entry(replica.OutboxOwn, 0), want: entry(replica.OutboxTakenBack, 3)},
	} {
		t.Run(name, func(t *testing.T) {
			waiting := rest
			if c.full {
				waiting = whole
			}
			err := s.d.eng.inTx(ctx, func(tx *sql.Tx) error {
				files := ownFiles{written: map[string]writtenOp{}, lacking: map[uint64]ownContent{}, waiting: map[uint64]bool{2: true, 3: true}, sent: sentColumns{}}
				if c.file {
					if _, err := tx.ExecContext(ctx, `DELETE FROM sync_history WHERE device_id = ? AND seq = 3`, s.d.dev.ID); err != nil {
						return err
					}
					files.lacking[3] = ownContent{ops: []op.Op{whole}, opened: true, clockEpoch: 1}
					files.written[whole.HLC], files.waiting = writtenOp{whole, 3}, nil
				}
				if c.restored {
					if _, err := tx.ExecContext(ctx, `DELETE FROM sync_history WHERE device_id = ? AND seq = 2`, s.d.dev.ID); err != nil {
						return err
					}
					files.sent.add(rest)
				}
				if c.own || c.inVoid || c.unsent {
					if err := recordOwnUndone(ctx, tx, core, op.Op{T: whole.T, PK: whole.PK, HLC: "erasure"}, c.inVoid); err != nil {
						return err
					}
					if err := replica.NoteErased(ctx, tx, whole, "erasure"); err != nil {
						return err
					}
				}
				if c.own {
					if _, err := tx.ExecContext(ctx, `UPDATE sync_undone_purges SET sent = NULL`); err != nil {
						return err
					}
					if _, err := tx.ExecContext(ctx, `DELETE FROM sync_erased_changes`); err != nil {
						return err
					}
				}
				if c.waits != nil {
					raw, err := json.Marshal(waiting)
					if err != nil {
						return err
					}
					if _, err := tx.ExecContext(ctx, `INSERT INTO sync_outbox (scope, hlc, op, clock_epoch, taken_back, taken_from) VALUES (?, ?, ?, 1, ?, NULLIF(?, 0))`,
						core, whole.HLC, string(raw), c.waits.taken, c.waits.from); err != nil {
						return err
					}
				}
				var voids []voidSegment
				for _, seq := range c.voids {
					voids = append(voids, voidSegment{seq: seq})
				}
				if ok, err := s.d.eng.takeBack(ctx, tx, s.d.club.Chain(), core, voids, files, 2, c.own || c.unsent); err != nil || !ok {
					t.Errorf("taken back %v, %v", ok, err)
				}
				got, err := readOutbox(ctx, tx)
				if err != nil {
					return err
				}
				want, set := c.want, whole.Set
				if c.unsent {
					set = rest.Set
				}
				if want == nil {
					want, set = c.waits, waiting.Set
				}
				switch {
				case want == nil && len(got) == 0:
				case want == nil || len(got) != 1 || got[0].taken != want.taken || got[0].from != want.from || !maps.Equal(got[0].op.Set, set):
					t.Errorf("outbox %+v, want %+v with %v", got, want, set)
				}
				return rollback
			})
			if !errors.Is(err, rollback) {
				t.Fatal(err)
			}
		})
	}
}
