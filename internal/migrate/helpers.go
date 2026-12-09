package migrate

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// ---------------------------------------------------------------------------------------------
// Collections and validators
// ---------------------------------------------------------------------------------------------

// CollectionSpec declares a collection with its validator and indexes.
type CollectionSpec struct {
	Name      string
	Validator bson.M // $jsonSchema document; nil = no validator
	Indexes   []IndexSpec
}

// IndexSpec declares one secondary index.
type IndexSpec struct {
	Name               string
	Keys               bson.D
	Unique             bool
	Sparse             bool
	ExpireAfterSeconds *int32
	Partial            bson.M
}

// TTL is a helper for ExpireAfterSeconds.
func TTL(sec int32) *int32 { return &sec }

func collectionOptions(ctx context.Context, d *mongo.Database, name string) (bson.Raw, bool, error) {
	specs, err := d.ListCollectionSpecifications(ctx, bson.M{"name": name})
	if err != nil {
		return nil, false, err
	}
	if len(specs) == 0 {
		return nil, false, nil
	}
	return specs[0].Options, true, nil
}

// EnsureCollection creates the collection (with its validator) if missing, then reconciles the
// validator and indexes.
func EnsureCollection(ctx context.Context, m *Ctx, spec CollectionSpec) error {
	_, exists, err := collectionOptions(ctx, m.DB, spec.Name)
	if err != nil {
		return err
	}
	if !exists {
		if m.DryRun {
			m.planf("create collection %s", spec.Name)
		} else {
			opts := options.CreateCollection()
			if spec.Validator != nil {
				opts.SetValidator(spec.Validator).SetValidationLevel("moderate").SetValidationAction("error")
			}
			if err := m.DB.CreateCollection(ctx, spec.Name, opts); err != nil {
				var ce mongo.CommandError
				if !(errors.As(err, &ce) && ce.Code == 48) { // 48 NamespaceExists: concurrent create
					return fmt.Errorf("create %s: %w", spec.Name, err)
				}
			}
			m.logf("created collection %s", spec.Name)
		}
	}
	if spec.Validator != nil {
		if err := SetValidator(ctx, m, spec.Name, spec.Validator); err != nil {
			return err
		}
	}
	for _, ix := range spec.Indexes {
		if err := CreateIndexIfMissing(ctx, m, spec.Name, ix); err != nil {
			return err
		}
	}
	return nil
}

// SetValidator applies a $jsonSchema validator with validationLevel moderate / action error.
// A validator that tightens the previous one (new required fields, narrowed enums or types) in a
// non-Contract migration produces a warning (plan R4 §2.5).
func SetValidator(ctx context.Context, m *Ctx, coll string, validator bson.M) error {
	raw, exists, err := collectionOptions(ctx, m.DB, coll)
	if err != nil {
		return err
	}
	var current struct {
		Validator        bson.M `bson:"validator"`
		ValidationLevel  string `bson:"validationLevel"`
		ValidationAction string `bson:"validationAction"`
	}
	if exists && raw != nil {
		_ = bson.Unmarshal(raw, &current)
	}
	same := canon(current.Validator) == canon(validator) &&
		current.ValidationLevel == "moderate" && current.ValidationAction == "error"
	if exists && same {
		return nil
	}
	if exists && current.Validator != nil && m.Kind != KindContract {
		for _, t := range Tightenings(current.Validator, validator) {
			m.warnf("migration %d tightens validator on %s (%s) but is not a Contract migration", m.Version, coll, t)
		}
	}
	if m.DryRun {
		m.planf("set validator on %s", coll)
		return nil
	}
	if !exists {
		return nil // EnsureCollection created it with the validator already
	}
	err = m.DB.RunCommand(ctx, bson.D{
		{Key: "collMod", Value: coll},
		{Key: "validator", Value: validator},
		{Key: "validationLevel", Value: "moderate"},
		{Key: "validationAction", Value: "error"},
	}).Err()
	if err != nil {
		return fmt.Errorf("collMod %s: %w", coll, err)
	}
	m.logf("validator updated on %s", coll)
	return nil
}

// Tightenings lists the ways newV is stricter than oldV within $jsonSchema: fields added to
// `required`, values removed from an `enum`, and bsonType sets narrowed. Recurses into
// `properties`.
func Tightenings(oldV, newV bson.M) []string {
	o, _ := normalize(oldV).(map[string]any)
	n, _ := normalize(newV).(map[string]any)
	os, _ := o["$jsonSchema"].(map[string]any)
	ns, _ := n["$jsonSchema"].(map[string]any)
	var out []string
	tightenSchema("", os, ns, &out)
	return out
}

func strSet(v any) map[string]bool {
	s := map[string]bool{}
	switch t := v.(type) {
	case string:
		s[t] = true
	case []any:
		for _, e := range t {
			s[fmt.Sprint(e)] = true
		}
	}
	return s
}

func tightenSchema(path string, o, n map[string]any, out *[]string) {
	if n == nil {
		return
	}
	if o == nil {
		o = map[string]any{}
	}
	oldReq := strSet(o["required"])
	for r := range strSet(n["required"]) {
		if !oldReq[r] {
			*out = append(*out, fmt.Sprintf("%srequired +%s", path, r))
		}
	}
	if ne, ok := n["enum"]; ok {
		if oe, ok := o["enum"]; !ok {
			*out = append(*out, fmt.Sprintf("%senum added", path))
		} else {
			newSet := strSet(ne)
			for v := range strSet(oe) {
				if !newSet[v] {
					*out = append(*out, fmt.Sprintf("%senum -%s", path, v))
				}
			}
		}
	}
	if nt, ok := n["bsonType"]; ok {
		if ot, ok := o["bsonType"]; !ok {
			*out = append(*out, fmt.Sprintf("%sbsonType added", path))
		} else {
			newSet := strSet(nt)
			for v := range strSet(ot) {
				if !newSet[v] {
					*out = append(*out, fmt.Sprintf("%sbsonType -%s", path, v))
				}
			}
		}
	}
	np, _ := n["properties"].(map[string]any)
	op, _ := o["properties"].(map[string]any)
	for k, nv := range np {
		nm, _ := nv.(map[string]any)
		var om map[string]any
		if op != nil {
			om, _ = op[k].(map[string]any)
		}
		if om == nil {
			// A brand-new optional property only tightens if it constrains a field that may
			// already exist in documents; treat any new constraint as potentially tightening only
			// when the field is also newly required (handled above).
			continue
		}
		tightenSchema(path+k+".", om, nm, out)
	}
	ni, _ := n["items"].(map[string]any)
	oi, _ := o["items"].(map[string]any)
	if ni != nil && oi != nil {
		tightenSchema(path+"[].", oi, ni, out)
	}
}

// ---------------------------------------------------------------------------------------------
// Indexes
// ---------------------------------------------------------------------------------------------

type liveIndex struct {
	Name               string `bson:"name"`
	Key                bson.D `bson:"key"`
	Unique             bool   `bson:"unique"`
	Sparse             bool   `bson:"sparse"`
	ExpireAfterSeconds *int32 `bson:"expireAfterSeconds"`
	Partial            bson.M `bson:"partialFilterExpression"`
}

func listIndexes(ctx context.Context, d *mongo.Database, coll string) (map[string]liveIndex, error) {
	cur, err := d.Collection(coll).Indexes().List(ctx)
	if err != nil {
		var ce mongo.CommandError
		if errors.As(err, &ce) && ce.Code == 26 { // NamespaceNotFound
			return map[string]liveIndex{}, nil
		}
		return nil, err
	}
	var all []liveIndex
	if err := cur.All(ctx, &all); err != nil {
		return nil, err
	}
	out := map[string]liveIndex{}
	for _, ix := range all {
		out[ix.Name] = ix
	}
	return out, nil
}

func (s IndexSpec) describe() string {
	d := fmt.Sprintf("%s{%s}", s.Name, orderedKeys(s.Keys))
	if s.Unique {
		d += " unique"
	}
	if s.Sparse {
		d += " sparse"
	}
	if s.ExpireAfterSeconds != nil {
		d += fmt.Sprintf(" ttl=%ds", *s.ExpireAfterSeconds)
	}
	if s.Partial != nil {
		d += " partial=" + canon(s.Partial)
	}
	return d
}

func indexMatches(spec IndexSpec, live liveIndex) bool {
	if orderedKeys(spec.Keys) != orderedKeys(live.Key) || spec.Unique != live.Unique || spec.Sparse != live.Sparse {
		return false
	}
	if (spec.ExpireAfterSeconds == nil) != (live.ExpireAfterSeconds == nil) {
		return false
	}
	if spec.ExpireAfterSeconds != nil && *spec.ExpireAfterSeconds != *live.ExpireAfterSeconds {
		return false
	}
	return canon(spec.Partial) == canon(live.Partial)
}

func indexModel(spec IndexSpec) mongo.IndexModel {
	o := options.Index().SetName(spec.Name)
	if spec.Unique {
		o.SetUnique(true)
	}
	if spec.Sparse {
		o.SetSparse(true)
	}
	if spec.ExpireAfterSeconds != nil {
		o.SetExpireAfterSeconds(*spec.ExpireAfterSeconds)
	}
	if spec.Partial != nil {
		o.SetPartialFilterExpression(spec.Partial)
	}
	return mongo.IndexModel{Keys: spec.Keys, Options: o}
}

// CreateIndexIfMissing builds the index unless an identical one exists. An index with the same
// name but a different spec is an error: change specs with ReplaceIndex, never by dropping first.
func CreateIndexIfMissing(ctx context.Context, m *Ctx, coll string, spec IndexSpec) error {
	live, err := listIndexes(ctx, m.DB, coll)
	if err != nil {
		return err
	}
	if cur, ok := live[spec.Name]; ok {
		if indexMatches(spec, cur) {
			return nil
		}
		return fmt.Errorf("index %s.%s exists with a different spec; use ReplaceIndex with a new name", coll, spec.Name)
	}
	if m.DryRun {
		m.planf("create index %s.%s", coll, spec.describe())
		return nil
	}
	if _, err := m.DB.Collection(coll).Indexes().CreateOne(ctx, indexModel(spec)); err != nil {
		return fmt.Errorf("create index %s.%s: %w", coll, spec.Name, err)
	}
	m.logf("created index %s.%s", coll, spec.Name)
	return nil
}

// ReplaceIndex builds newSpec (which must have a new name), verifies it, then drops oldName.
func ReplaceIndex(ctx context.Context, m *Ctx, coll, oldName string, newSpec IndexSpec) error {
	if oldName == newSpec.Name {
		return fmt.Errorf("ReplaceIndex: new index must have a different name than %s", oldName)
	}
	if err := CreateIndexIfMissing(ctx, m, coll, newSpec); err != nil {
		return err
	}
	if m.DryRun {
		m.planf("drop index %s.%s (after %s is built)", coll, oldName, newSpec.Name)
		return nil
	}
	if err := VerifyIndex(ctx, m.DB, coll, newSpec); err != nil {
		return fmt.Errorf("ReplaceIndex: new index not verified, keeping %s: %w", oldName, err)
	}
	return DropIndexIfExists(ctx, m, coll, oldName)
}

// DropIndexIfExists drops an index by name (Contract migrations).
func DropIndexIfExists(ctx context.Context, m *Ctx, coll, name string) error {
	live, err := listIndexes(ctx, m.DB, coll)
	if err != nil {
		return err
	}
	if _, ok := live[name]; !ok {
		return nil
	}
	if m.DryRun {
		m.planf("drop index %s.%s", coll, name)
		return nil
	}
	return m.DB.Collection(coll).Indexes().DropOne(ctx, name)
}

// VerifyIndex checks that an index with exactly this spec exists.
func VerifyIndex(ctx context.Context, d *mongo.Database, coll string, spec IndexSpec) error {
	live, err := listIndexes(ctx, d, coll)
	if err != nil {
		return err
	}
	cur, ok := live[spec.Name]
	if !ok {
		return fmt.Errorf("index %s.%s missing", coll, spec.Name)
	}
	if !indexMatches(spec, cur) {
		return fmt.Errorf("index %s.%s differs from spec %s", coll, spec.Name, spec.describe())
	}
	return nil
}

// VerifyCollection checks existence, validator and indexes.
func VerifyCollection(ctx context.Context, d *mongo.Database, spec CollectionSpec) error {
	raw, exists, err := collectionOptions(ctx, d, spec.Name)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("collection %s missing", spec.Name)
	}
	if spec.Validator != nil {
		var cur struct {
			Validator        bson.M `bson:"validator"`
			ValidationLevel  string `bson:"validationLevel"`
			ValidationAction string `bson:"validationAction"`
		}
		_ = bson.Unmarshal(raw, &cur)
		if canon(cur.Validator) != canon(spec.Validator) || cur.ValidationLevel != "moderate" || cur.ValidationAction != "error" {
			return fmt.Errorf("collection %s validator differs from spec", spec.Name)
		}
	}
	for _, ix := range spec.Indexes {
		if err := VerifyIndex(ctx, d, spec.Name, ix); err != nil {
			return err
		}
	}
	return nil
}

// ---------------------------------------------------------------------------------------------
// Roles
// ---------------------------------------------------------------------------------------------

// Privilege is one collection-scoped grant in the role's own database.
type Privilege struct {
	Collection string
	Actions    []string
}

// RoleSpec declares a custom role in the migration's database.
type RoleSpec struct {
	Name       string
	Privileges []Privilege
}

func (r RoleSpec) privilegesDoc(dbName string) bson.A {
	ps := append([]Privilege(nil), r.Privileges...)
	sort.Slice(ps, func(i, j int) bool { return ps[i].Collection < ps[j].Collection })
	out := bson.A{}
	for _, p := range ps {
		acts := bson.A{}
		for _, a := range sortedStrings(p.Actions) {
			acts = append(acts, a)
		}
		out = append(out, bson.D{
			{Key: "resource", Value: bson.D{{Key: "db", Value: dbName}, {Key: "collection", Value: p.Collection}}},
			{Key: "actions", Value: acts},
		})
	}
	return out
}

func privilegeKey(dbName string, privs bson.A) string {
	var lines []string
	for _, p := range privs {
		n, _ := normalize(p).(map[string]any)
		res, _ := n["resource"].(map[string]any)
		var acts []string
		if a, ok := n["actions"].([]any); ok {
			for _, x := range a {
				acts = append(acts, fmt.Sprint(x))
			}
		}
		lines = append(lines, fmt.Sprintf("%v.%v:%s", res["db"], res["collection"], strings.Join(sortedStrings(acts), "|")))
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

func liveRole(ctx context.Context, d *mongo.Database, name string) (bson.A, bool, error) {
	var res struct {
		Roles []struct {
			Privileges bson.A `bson:"privileges"`
		} `bson:"roles"`
	}
	err := d.RunCommand(ctx, bson.D{
		{Key: "rolesInfo", Value: bson.D{{Key: "role", Value: name}, {Key: "db", Value: d.Name()}}},
		{Key: "showPrivileges", Value: true},
	}).Decode(&res)
	if err != nil {
		return nil, false, err
	}
	if len(res.Roles) == 0 {
		return nil, false, nil
	}
	return res.Roles[0].Privileges, true, nil
}

// RoleUpsert creates or updates a custom role so its privileges equal the spec exactly.
func RoleUpsert(ctx context.Context, m *Ctx, role RoleSpec) error {
	want := role.privilegesDoc(m.DB.Name())
	have, exists, err := liveRole(ctx, m.DB, role.Name)
	if err != nil {
		return fmt.Errorf("rolesInfo %s: %w", role.Name, err)
	}
	if exists && privilegeKey(m.DB.Name(), have) == privilegeKey(m.DB.Name(), want) {
		return nil
	}
	if m.DryRun {
		verb := "create"
		if exists {
			verb = "update"
		}
		m.planf("%s role %s (%d privileges)", verb, role.Name, len(want))
		return nil
	}
	if !exists {
		err = m.DB.RunCommand(ctx, bson.D{
			{Key: "createRole", Value: role.Name},
			{Key: "privileges", Value: want},
			{Key: "roles", Value: bson.A{}},
		}).Err()
		if err != nil {
			return fmt.Errorf("createRole %s: %w", role.Name, err)
		}
		m.logf("createRole %s", role.Name)
		return nil
	}
	// An existing role is changed by granting the missing actions, then revoking the extra ones
	// (expand before contract). updateRole is not used: it needs revokeRole on every database of
	// the cluster, while these two commands only need grantRole/revokeRole on this database,
	// which is all the migrator user holds.
	grant, revoke := privilegeDelta(m.DB.Name(), have, want)
	if len(grant) > 0 {
		if err := m.DB.RunCommand(ctx, bson.D{{Key: "grantPrivilegesToRole", Value: role.Name}, {Key: "privileges", Value: grant}}).Err(); err != nil {
			return fmt.Errorf("grantPrivilegesToRole %s: %w", role.Name, err)
		}
	}
	if len(revoke) > 0 {
		if err := m.DB.RunCommand(ctx, bson.D{{Key: "revokePrivilegesFromRole", Value: role.Name}, {Key: "privileges", Value: revoke}}).Err(); err != nil {
			return fmt.Errorf("revokePrivilegesFromRole %s: %w", role.Name, err)
		}
	}
	m.logf("updated role %s (+%d/-%d privilege entries)", role.Name, len(grant), len(revoke))
	return nil
}

// privilegeDelta returns the privileges to grant (actions in want but not have) and to revoke
// (actions in have but not want), per collection resource.
func privilegeDelta(dbName string, have, want bson.A) (grant, revoke bson.A) {
	index := func(privs bson.A) map[string]map[string]bool {
		out := map[string]map[string]bool{}
		for _, p := range privs {
			n, _ := normalize(p).(map[string]any)
			res, _ := n["resource"].(map[string]any)
			coll := fmt.Sprint(res["collection"])
			if fmt.Sprint(res["db"]) != dbName {
				continue
			}
			if out[coll] == nil {
				out[coll] = map[string]bool{}
			}
			if a, ok := n["actions"].([]any); ok {
				for _, x := range a {
					out[coll][fmt.Sprint(x)] = true
				}
			}
		}
		return out
	}
	h, w := index(have), index(want)
	diff := func(a, b map[string]map[string]bool) bson.A {
		colls := make([]string, 0, len(a))
		for c := range a {
			colls = append(colls, c)
		}
		sort.Strings(colls)
		out := bson.A{}
		for _, c := range colls {
			var acts []string
			for act := range a[c] {
				if !b[c][act] {
					acts = append(acts, act)
				}
			}
			if len(acts) == 0 {
				continue
			}
			sort.Strings(acts)
			arr := bson.A{}
			for _, x := range acts {
				arr = append(arr, x)
			}
			out = append(out, bson.D{
				{Key: "resource", Value: bson.D{{Key: "db", Value: dbName}, {Key: "collection", Value: c}}},
				{Key: "actions", Value: arr},
			})
		}
		return out
	}
	return diff(w, h), diff(h, w)
}

// VerifyRole checks the role's privileges equal the spec.
func VerifyRole(ctx context.Context, d *mongo.Database, role RoleSpec) error {
	have, exists, err := liveRole(ctx, d, role.Name)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("role %s missing", role.Name)
	}
	if privilegeKey(d.Name(), have) != privilegeKey(d.Name(), role.privilegesDoc(d.Name())) {
		return fmt.Errorf("role %s privileges differ from spec", role.Name)
	}
	return nil
}

// ---------------------------------------------------------------------------------------------
// Data migrations
// ---------------------------------------------------------------------------------------------

// Progress is the resumable state of a data migration.
type Progress struct {
	Cursor any   `bson:"cursor"`
	Done   int64 `bson:"done"`
	Total  int64 `bson:"total"`
}

// BatchOptions tunes BatchUpdate.
type BatchOptions struct {
	BatchSize int           // default 500
	MaxTime   time.Duration // per-batch server time limit, default 30s
}

// BatchUpdate walks coll in _id order over documents matching filter and applies fn to each,
// saving the _id cursor after every batch so an interrupted run resumes where it stopped. fn
// returns the update document for one document, or nil to skip it. fn must be idempotent.
// Collections listed as append-only are refused.
func BatchUpdate(ctx context.Context, m *Ctx, coll string, filter bson.M, fn func(doc bson.Raw) (bson.M, error), o BatchOptions) error {
	switch coll {
	case "event_revisions", "payment_events", "audit_logs":
		return fmt.Errorf("BatchUpdate: %s is append-only and is never rewritten; version documents with schemaV instead", coll)
	}
	if o.BatchSize <= 0 {
		o.BatchSize = 500
	}
	if o.MaxTime <= 0 {
		o.MaxTime = 30 * time.Second
	}
	c := m.DB.Collection(coll)
	if m.DryRun {
		n, err := c.CountDocuments(ctx, filter)
		if err != nil {
			return err
		}
		m.planf("data: would scan %d documents in %s (batches of %d)", n, coll, o.BatchSize)
		return nil
	}

	var p Progress
	if m.loadProgress != nil {
		if saved := m.loadProgress(); saved != nil {
			p = *saved
		}
	}
	if p.Total == 0 {
		n, err := c.CountDocuments(ctx, filter)
		if err != nil {
			return err
		}
		p.Total = n
	}
	batches := 0
	for {
		f := bson.M{}
		for k, v := range filter {
			f[k] = v
		}
		if p.Cursor != nil {
			f["_id"] = bson.M{"$gt": p.Cursor}
		}
		// Each batch is bounded by its own deadline (the v2 driver maps it to maxTimeMS).
		bctx, cancel := context.WithTimeout(ctx, o.MaxTime)
		docs, err := func() ([]bson.Raw, error) {
			cur, err := c.Find(bctx, f, options.Find().
				SetSort(bson.D{{Key: "_id", Value: 1}}).
				SetLimit(int64(o.BatchSize)))
			if err != nil {
				return nil, err
			}
			var docs []bson.Raw
			return docs, cur.All(bctx, &docs)
		}()
		if err != nil {
			cancel()
			return err
		}
		if len(docs) == 0 {
			cancel()
			return nil
		}
		var models []mongo.WriteModel
		for _, doc := range docs {
			upd, err := fn(doc)
			if err != nil {
				cancel()
				return err
			}
			if upd != nil {
				models = append(models, mongo.NewUpdateOneModel().
					SetFilter(bson.M{"_id": doc.Lookup("_id")}).SetUpdate(upd))
			}
		}
		if len(models) > 0 {
			if _, err := c.BulkWrite(bctx, models, options.BulkWrite().SetOrdered(false)); err != nil {
				cancel()
				return err
			}
		}
		cancel()
		var last struct {
			ID any `bson:"_id"`
		}
		_ = bson.Unmarshal(docs[len(docs)-1], &last)
		p.Cursor = last.ID
		p.Done += int64(len(docs))
		if m.saveProgress != nil {
			if err := m.saveProgress(ctx, p); err != nil {
				return err
			}
		}
		batches++
		m.logf("%s: %d/%d", coll, p.Done, p.Total)
		if m.failAfterBatches > 0 && batches >= m.failAfterBatches {
			return errors.New("injected failure (test hook)")
		}
		if m.Throttle > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(m.Throttle):
			}
		}
	}
}
