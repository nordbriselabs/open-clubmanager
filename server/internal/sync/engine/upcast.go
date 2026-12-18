package engine

import (
	"fmt"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
)

// groupQualificationRulesSchema is the schema version that adds the synced
// table group_qualification_rules (#295).
const groupQualificationRulesSchema = 2

// upcasters[n] converts ops of schema version n to version n+1 (§16): rename
// columns, set defaults, drop removed columns. Every migration that changes
// a synced table raises segment.SchemaVersion and adds one here.
var upcasters = map[int]func([]op.Op) ([]op.Op, error){
	groupQualificationRulesSchema - 1: upcastAddedTables("group_qualification_rules"),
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
