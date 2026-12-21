package engine

import (
	"fmt"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
)

// groupQualificationRulesSchema is the schema version that adds the synced
// table group_qualification_rules (#295).
const groupQualificationRulesSchema = 4

// assembliesSchema is the schema version that adds the event category
// assembly and the synced tables assemblies and assembly_agenda_items (#318).
const assembliesSchema = 5

// votingMinAgeSchema is the schema version that adds the column
// assemblies.voting_min_age (#320).
const votingMinAgeSchema = 6

// quorumSchema is the schema version that adds the columns
// assemblies.quorum_kind and assemblies.quorum_value (#321).
const quorumSchema = 7

// resolutionsSchema is the schema version that adds the synced table
// assembly_resolutions (#322).
const resolutionsSchema = 8

// purgeSchema is the schema version that adds purge ops and purge marks in
// snapshots (#337, ADR 0004).
const purgeSchema = replica.PurgeSchema

// taskInventorySchema is the schema version that adds the column
// tasks.linked_inventory_id (#472).
const taskInventorySchema = 10

// resolutionElectionSchema is the schema version that adds the columns
// assembly_resolutions.election_role_id and election_member_id (#323).
const resolutionElectionSchema = 11

// upcasters[n] converts ops of schema version n to version n+1 (§16): rename
// columns, set defaults, drop removed columns. Every migration that changes
// a synced table raises segment.SchemaVersion and adds one here.
var upcasters = map[int]func([]op.Op) ([]op.Op, error){
	1:                                 upcastAddedColumns(map[string][]string{"members": {"gender"}}),
	2:                                 upcastAddedColumns(map[string][]string{"tasks": {"linked_event_id"}}),
	groupQualificationRulesSchema - 1: upcastAddedTables("group_qualification_rules"),
	assembliesSchema - 1: upcastAll(
		upcastAddedTables("assemblies", "assembly_agenda_items"),
		upcastAddedValues("events", "category", "assembly"),
	),
	// The column has the default 16, which a missing value keeps on insert.
	votingMinAgeSchema - 1: upcastAddedColumns(map[string][]string{"assemblies": {"voting_min_age"}}),
	// The columns have the defaults 'none' and 0, which missing values keep
	// on insert.
	quorumSchema - 1:      upcastAddedColumns(map[string][]string{"assemblies": {"quorum_kind", "quorum_value"}}),
	resolutionsSchema - 1: upcastAddedTables("assembly_resolutions"),
	purgeSchema - 1:       upcastNoPurge,
	// A missing column keeps its value, on insert NULL (no link).
	taskInventorySchema - 1: upcastAddedColumns(map[string][]string{"tasks": {"linked_inventory_id"}}),
	// Missing columns keep their values, on insert NULL (no election).
	resolutionElectionSchema - 1: upcastAddedColumns(map[string][]string{
		"assembly_resolutions": {"election_role_id", "election_member_id"}}),
}

// upcastNoPurge is the upcaster to the version that introduces purges: ops
// of the previous version stay as they are. An op of the previous version
// that carries purge cannot come from an app of that version, which refuses
// purges, and is refused (§16).
func upcastNoPurge(ops []op.Op) ([]op.Op, error) {
	for _, o := range ops {
		if o.Purge != nil {
			return nil, fmt.Errorf("purge on %s did not exist in the schema of this segment", o.T)
		}
	}
	return ops, nil
}

// upcastAll chains upcasters of one version.
func upcastAll(steps ...func([]op.Op) ([]op.Op, error)) func([]op.Op) ([]op.Op, error) {
	return func(ops []op.Op) ([]op.Op, error) {
		for _, step := range steps {
			var err error
			if ops, err = step(ops); err != nil {
				return nil, err
			}
		}
		return ops, nil
	}
}

// upcastAddedValues returns the upcaster of a version that only allows new
// values in an existing column: ops of the previous version stay as they
// are. An op of the previous version that sets one of the new values cannot
// come from an app of that version, whose store refuses them, and is refused.
func upcastAddedValues(table, column string, added ...string) func([]op.Op) ([]op.Op, error) {
	return func(ops []op.Op) ([]op.Op, error) {
		for _, o := range ops {
			if o.T != table {
				continue
			}
			v, ok := o.Set[column].(string)
			if !ok {
				continue
			}
			for _, a := range added {
				if v == a {
					return nil, fmt.Errorf("%s.%s = %s did not exist in the schema of this segment", table, column, a)
				}
			}
		}
		return ops, nil
	}
}

// upcastAddedColumns returns the upcaster of a version that only adds
// optional columns (NULL means "not given"): ops of the previous version
// stay as they are, since a missing column keeps its value or, on insert,
// its NULL default. An op of the previous version that names an added column
// cannot come from an app of that version (§16: columns are never reused) and
// is refused.
func upcastAddedColumns(added map[string][]string) func([]op.Op) ([]op.Op, error) {
	return func(ops []op.Op) ([]op.Op, error) {
		for _, o := range ops {
			for _, c := range added[o.T] {
				if _, ok := o.Set[c]; ok {
					return nil, fmt.Errorf("%s.%s did not exist in the schema of this segment", o.T, c)
				}
			}
		}
		return ops, nil
	}
}

// upcastAddedTables returns the upcaster of a version that only adds synced
// tables: ops of the previous version stay as they are. An op of the previous
// version that targets an added table cannot come from an app of that
// version and is refused.
func upcastAddedTables(added ...string) func([]op.Op) ([]op.Op, error) {
	return func(ops []op.Op) ([]op.Op, error) {
		for _, o := range ops {
			for _, t := range added {
				if o.T == t {
					return nil, fmt.Errorf("table %s did not exist in the schema of this segment", t)
				}
			}
		}
		return ops, nil
	}
}

// upcastOps converts ops written with schema version from to the local
// version (§13.3 step 1). Callers have rejected versions above the local one.
func upcastOps(from int, ops []op.Op) ([]op.Op, error) {
	for v := from; v < segment.SchemaVersion; v++ {
		up, ok := upcasters[v]
		if !ok {
			return nil, fmt.Errorf("no upcaster from schema %d", v)
		}
		var err error
		if ops, err = up(ops); err != nil {
			return nil, err
		}
	}
	return ops, nil
}
