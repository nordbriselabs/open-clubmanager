package replica

import (
	"context"
	"errors"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// Every error of DecodeSnapshot that is due to the content carries ErrInvalidOp:
// the engine takes any other one for an error of the database and ends the sync,
// which one file in the folder must not cause (§15.1).
func TestDecodeSnapshotContentErrors(t *testing.T) {
	conn := open(t)
	const clk = `"e":1,"h":"0000019a1b2c-0001","d":"` + devA + `"`
	row := func(table, pk, cells, more string) string {
		return `{"rows":[{"t":"` + table + `","pk":` + pk + `,"cells":{` + cells + `}` + more + `}],"pending":[]}`
	}
	pending := func(table, pk, set, clock, more string) string {
		return `{"rows":[],"pending":[{"t":"` + table + `","pk":` + pk + `,"set":` + set + `,"clock":{` + clock + `}` + more + `}]}`
	}
	const id, comment = `{"id":"m"}`, `"comment":{"v":"x",` + clk + `}`
	const deleted = `"deleted_at":{"v":"` + tombstone + `",` + clk + `}`
	if _, err := DecodeSnapshot(ctx, conn, PurgeSchema, db.ScopeMembersCore, []byte(row("members", id, comment, ""))); err != nil {
		t.Fatalf("valid row: %v", err)
	}
	if _, err := DecodeSnapshot(ctx, conn, PurgeSchema, db.ScopeMembersCore, []byte(pending("members", id, `{"comment":"x"}`, clk, ""))); err != nil {
		t.Fatalf("valid waiting change: %v", err)
	}
	for name, tc := range map[string]struct {
		plain string
		want  error
	}{
		"empty":                {``, ErrInvalidOp},
		"no JSON":              {`{"rows":`, ErrInvalidOp},
		"another type":         {`{"rows":5}`, ErrInvalidOp},
		"unknown field":        {`{"rows":[],"pending":[],"x":1}`, ErrInvalidOp},
		"field twice":          {`{"rows":[],"rows":[]}`, ErrInvalidOp},
		"data after it":        {`{"rows":[],"pending":[]}{}`, ErrInvalidOp},
		"null row":             {`{"rows":[null]}`, ErrInvalidOp},
		"null waiting change":  {`{"pending":[null]}`, ErrInvalidOp},
		"unknown table":        {row("nothing", id, comment, ""), ErrInvalidOp},
		"table not synced":     {row("sync_club", id, comment, ""), ErrInvalidOp},
		"table of finance":     {row("donors", id, comment, ""), ErrInvalidOp},
		"unknown column":       {row("members", id, `"x":{"v":"x",`+clk+`}`, ""), ErrInvalidOp},
		"updated_at":           {row("members", id, `"updated_at":{"v":"x",`+clk+`}`, ""), ErrInvalidOp},
		"no cells":             {row("members", id, ``, ""), ErrInvalidOp},
		"key null":             {row("members", `null`, comment, ""), ErrInvalidOp},
		"key empty":            {row("members", `{"id":""}`, comment, ""), ErrInvalidOp},
		"key a number":         {row("members", `{"id":1}`, comment, ""), ErrInvalidOp},
		"key out of range":     {row("members", `{"id":1e700}`, comment, ""), ErrInvalidOp},
		"key an object":        {row("members", `{"id":{}}`, comment, ""), ErrInvalidOp},
		"key column unknown":   {row("members", `{"x":"m"}`, comment, ""), ErrInvalidOp},
		"key column too many":  {row("members", `{"id":"m","x":"m"}`, comment, ""), ErrInvalidOp},
		"cell of another key":  {row("members", id, `"id":{"v":"n",`+clk+`}`, ""), ErrInvalidOp},
		"cell an object":       {row("members", id, `"comment":{"v":{},`+clk+`}`, ""), ErrInvalidOp},
		"cell a list":          {row("members", id, `"id":{"v":[],`+clk+`}`, ""), ErrInvalidOp},
		"cell out of range":    {row("members", id, `"comment":{"v":1e700,`+clk+`}`, ""), ErrInvalidOp},
		"clock epoch 0":        {row("members", id, `"comment":{"v":"x","e":0,"h":"0000019a1b2c-0001","d":"`+devA+`"}`, ""), ErrInvalidOp},
		"clock epoch negative": {row("members", id, `"comment":{"v":"x","e":-1,"h":"0000019a1b2c-0001","d":"`+devA+`"}`, ""), ErrInvalidOp},
		"clock time":           {row("members", id, `"comment":{"v":"x","e":1,"h":"x","d":"`+devA+`"}`, ""), ErrInvalidOp},
		"clock device":         {row("members", id, `"comment":{"v":"x","e":1,"h":"0000019a1b2c-0001","d":"x"}`, ""), ErrInvalidOp},
		"value null":           {row("members", id, `"first_name":{"v":null,`+clk+`}`, ""), ErrInvalidValue},
		"value infinite":       {row("members", id, `"number":{"v":"1e999",`+clk+`}`, ""), ErrInvalidValue},
		"purge of columns":     {row("members", id, deleted, `,"purge":["comment"]`), ErrInvalidPurge},
		"purge empty":          {row("members", id, deleted, `,"purge":[]`), ErrInvalidPurge},
		"purge, no tombstone":  {row("members", id, comment, `,"purge":["*"]`), ErrInvalidPurge},
		"purge, zero clock":    {row("members", id, `"deleted_at":{"v":"x","e":0,"h":"","d":""}`, `,"purge":["*"]`), ErrInvalidPurge},
		"purge not allowed":    {row("roles", id, deleted, `,"purge":["*"]`), ErrInvalidPurge},

		"waiting, unknown table":      {pending("nothing", id, `{"comment":"x"}`, clk, ""), ErrInvalidOp},
		"waiting, table of finance":   {pending("donors", id, `{"name":"x"}`, clk, ""), ErrInvalidOp},
		"waiting, unknown column":     {pending("members", id, `{"x":"x"}`, clk, ""), ErrInvalidOp},
		"waiting, nothing set":        {pending("members", id, `null`, clk, ""), ErrInvalidOp},
		"waiting, key null":           {pending("members", `null`, `{"comment":"x"}`, clk, ""), ErrInvalidOp},
		"waiting, key out of range":   {pending("members", `{"id":1e700}`, `{"comment":"x"}`, clk, ""), ErrInvalidOp},
		"waiting, value out of range": {pending("members", id, `{"comment":1e700}`, clk, ""), ErrInvalidOp},
		"waiting, value a list":       {pending("members", id, `{"comment":[]}`, clk, ""), ErrInvalidOp},
		"waiting, value null":         {pending("members", id, `{"first_name":null}`, clk, ""), ErrInvalidValue},
		"waiting, zero clock":         {pending("members", id, `{"comment":"x"}`, `"e":0,"h":"","d":""`, ""), ErrInvalidOp},
		"waiting, clock epoch":        {pending("members", id, `{"comment":"x"}`, `"e":0,"h":"0000019a1b2c-0001","d":"`+devA+`"`, ""), ErrInvalidOp},
		"waiting, clock of a column": {pending("members", id, `{"comment":"x"}`, clk,
			`,"clocks":{"comment":{"e":1,"h":"x","d":"`+devA+`"}}`), ErrInvalidOp},
		"waiting, purge of columns":  {pending("members", id, `{"deleted_at":"x"}`, clk, `,"purge":["comment"]`), ErrInvalidPurge},
		"waiting, purge with values": {pending("members", id, `{"comment":"x"}`, clk, `,"purge":["*"]`), ErrInvalidPurge},
		"waiting, purge not allowed": {pending("roles", id, `{"deleted_at":"x"}`, clk, `,"purge":["*"]`), ErrInvalidPurge},
	} {
		s, err := DecodeSnapshot(ctx, conn, PurgeSchema, db.ScopeMembersCore, []byte(tc.plain))
		if !errors.Is(err, ErrInvalidOp) || !errors.Is(err, tc.want) {
			t.Errorf("%s: %+v, %v; want %v", name, s, err, tc.want)
		}
	}
}

// An error of the database or a cancellation while the columns of a table are read
// does not carry ErrInvalidOp, and the next call reads them again.
func TestDecodeSnapshotDatabaseError(t *testing.T) {
	forget := func() {
		metaMu.Lock()
		defer metaMu.Unlock()
		delete(metaCache, "roles")
	}
	plain := []byte(`{"rows":[{"t":"roles","pk":{"id":"r"},"cells":{"name":{"v":"R","e":0,"h":"","d":""}}}],"pending":[]}`)
	conn, closed := open(t), open(t)
	closed.Close()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	forget()
	if _, err := DecodeSnapshot(canceled, conn, PurgeSchema, db.ScopeMembersCore, plain); !errors.Is(err, context.Canceled) || errors.Is(err, ErrInvalidOp) {
		t.Errorf("canceled: %v", err)
	}
	forget()
	if _, err := DecodeSnapshot(ctx, closed, PurgeSchema, db.ScopeMembersCore, plain); err == nil || errors.Is(err, ErrInvalidOp) {
		t.Errorf("closed database: %v", err)
	}
	if _, err := DecodeSnapshot(ctx, conn, PurgeSchema, db.ScopeMembersCore, plain); err != nil {
		t.Errorf("afterwards: %v", err)
	}
}
