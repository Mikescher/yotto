// Package connections manages the external services (WebDAV, SCN, Git, YouTube, LLM) configured once and
// referenced by modules: CRUD with secret handling, usage tracking, connection tests and typed access for the clients.
package connections

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"yotto"
	"yotto/db"
	"yotto/models"
	"yotto/services/events"
	"yotto/services/live"

	"git.blackforestbytes.com/BlackForestBytes/goext/cmdext"
	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

type Config struct {
	// DataDir holds <data>/git (key files and known_hosts shared with the order export).
	DataDir string
	// HTTPClient is used for the WebDAV, YouTube and LLM clients built from connections; nil = each client's default.
	HTTPClient *http.Client
	// SCNSender delivers SCN messages; nil = goext/scn. Tests pass a fake.
	SCNSender SCNSender
	// Live announces finished YouTube logins; may be nil.
	Live *live.Broker
	// Stopping ends logins still waiting for the user; nil = never.
	Stopping context.Context
}

// Usage is one place that references a connection ("verwendet von").
type Usage struct {
	ConnectionID models.ConnectionID
	Label        string
	Href         string
}

type UsageFunc func(ctx context.Context) ([]Usage, error)

type Service struct {
	db     *db.Database
	events *events.Service
	conf   Config

	// TVBaseURL replaces youtube.com for YouTube accounts (tests).
	TVBaseURL string

	scnSender SCNSender

	mu     sync.Mutex
	usages []UsageFunc
	logins map[models.ConnectionID]*ytLogin
}

func New(d *db.Database, ev *events.Service, conf Config) *Service {
	s := &Service{db: d, events: ev, conf: conf, scnSender: conf.SCNSender, logins: map[models.ConnectionID]*ytLogin{}}
	if s.scnSender == nil {
		s.scnSender = sendGoextSCN
	}
	return s
}

// RegisterUsage adds a source of references; modules register one each.
func (s *Service) RegisterUsage(fn UsageFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.usages = append(s.usages, fn)
}

// Usages maps connections to the places that reference them.
func (s *Service) Usages(ctx context.Context) (map[models.ConnectionID][]Usage, error) {
	s.mu.Lock()
	fns := append([]UsageFunc(nil), s.usages...)
	s.mu.Unlock()
	res := map[models.ConnectionID][]Usage{}
	for _, fn := range fns {
		list, err := fn(ctx)
		if err != nil {
			return nil, err
		}
		for _, u := range list {
			res[u.ConnectionID] = append(res[u.ConnectionID], u)
		}
	}
	return res, nil
}

func (s *Service) List(ctx context.Context) ([]models.Connection, error) {
	return s.db.ListConnections(ctx)
}

func (s *Service) ListByType(ctx context.Context, t models.ConnectionType) ([]models.Connection, error) {
	all, err := s.db.ListConnections(ctx)
	if err != nil {
		return nil, err
	}
	var res []models.Connection
	for _, c := range all {
		if c.Type == t {
			res = append(res, c)
		}
	}
	return res, nil
}

func (s *Service) Get(ctx context.Context, id models.ConnectionID) (models.Connection, error) {
	c, err := s.db.GetConnection(ctx, id)
	if err != nil {
		return models.Connection{}, err
	}
	if c == nil {
		return models.Connection{}, exerr.New(yotto.ErrEntityNotFound, "Verbindung nicht gefunden.").Str("connection", string(id)).Build()
	}
	return *c, nil
}

// Values decodes the stored config; secrets included, never render them.
func Values(c models.Connection) map[string]string {
	res := map[string]string{}
	_ = json.Unmarshal([]byte(c.Config), &res)
	return res
}

// Decode reads the config of a connection of type t into T (one of the *Config structs).
func Decode[T any](c models.Connection, t models.ConnectionType) (T, error) {
	var res T
	if c.Type != t {
		return res, exerr.New(yotto.ErrConfig, "Verbindung „"+c.Name+"“ ist keine "+t.Description()+"-Verbindung.").
			Str("connection", string(c.ID)).Str("type", string(c.Type)).Build()
	}
	if err := json.Unmarshal([]byte(c.Config), &res); err != nil {
		return res, exerr.Wrap(err, "invalid connection config").WithType(yotto.ErrConfig).Str("connection", string(c.ID)).Build()
	}
	return res, nil
}

// Load reads connection id of type t into T.
func Load[T any](ctx context.Context, s *Service, id models.ConnectionID, t models.ConnectionType) (T, models.Connection, error) {
	c, err := s.Get(ctx, id)
	if err != nil {
		var zero T
		return zero, c, err
	}
	v, err := Decode[T](c, t)
	return v, c, err
}

func (s *Service) Git(ctx context.Context, id models.ConnectionID) (GitConfig, error) {
	cfg, _, err := Load[GitConfig](ctx, s, id, models.ConnectionTypeGit)
	if cfg.Branch == "" {
		cfg.Branch = DefaultBranch
	}
	return cfg, err
}

func (s *Service) SCN(ctx context.Context, id models.ConnectionID) (SCNConfig, error) {
	cfg, _, err := Load[SCNConfig](ctx, s, id, models.ConnectionTypeSCN)
	return cfg, err
}

// normalize merges input over the stored values: fields are trimmed, empty secrets keep the stored value,
// defaults fill empty non-secret fields; then everything is validated.
func normalize(spec TypeSpec, stored map[string]string, input map[string]string) (map[string]string, []string, error) {
	res := map[string]string{}
	var changed []string
	for _, f := range spec.Fields {
		v := strings.TrimSpace(strings.ReplaceAll(input[f.Name], "\r\n", "\n"))
		if f.Secret && v == "" {
			v = stored[f.Name]
		}
		if !f.Secret && v == "" {
			v = f.Default
		}
		if v == "" && f.Required {
			return nil, nil, exerr.New(yotto.ErrValidation, f.Label+": Pflichtfeld.").Str("field", f.Name).Build()
		}
		if v != "" && f.Validate != nil {
			if err := f.Validate(v); err != nil {
				return nil, nil, exerr.New(yotto.ErrValidation, f.Label+": "+err.Error()).Str("field", f.Name).Build()
			}
		}
		if v != stored[f.Name] {
			changed = append(changed, f.Name)
		}
		if v != "" {
			res[f.Name] = v
		}
	}
	keepStored(spec, stored, res)
	return res, changed, nil
}

func (s *Service) validateName(ctx context.Context, name string, self models.ConnectionID) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 100 {
		return "", exerr.New(yotto.ErrValidation, "Name: 1 bis 100 Zeichen.").Build()
	}
	ex, err := s.db.GetConnectionByName(ctx, name)
	if err != nil {
		return "", err
	}
	if ex != nil && ex.ID != self {
		return "", exerr.New(yotto.ErrValidation, "Name: „"+name+"“ gibt es schon.").Build()
	}
	return name, nil
}

func encode(values map[string]string) (string, error) {
	raw, err := json.Marshal(values)
	if err != nil {
		return "", exerr.Wrap(err, "failed to encode connection config").Build()
	}
	return string(raw), nil
}

// publicDetails lists the non-secret values for events; secrets appear only as "set".
func publicDetails(spec TypeSpec, values map[string]string) map[string]string {
	res := map[string]string{}
	for _, f := range spec.Fields {
		v := values[f.Name]
		if f.Secret && v != "" {
			v = "(set)"
		}
		if v != "" {
			res[f.Name] = v
		}
	}
	return res
}

func (s *Service) Create(ctx context.Context, t models.ConnectionType, name string, input map[string]string, actor *models.AccountID) (models.Connection, error) {
	spec, ok := Spec(t)
	if !ok {
		return models.Connection{}, exerr.New(yotto.ErrValidation, "Unbekannter Verbindungstyp.").Str("type", string(t)).Build()
	}
	name, err := s.validateName(ctx, name, "")
	if err != nil {
		return models.Connection{}, err
	}
	values, _, err := normalize(spec, map[string]string{}, input)
	if err != nil {
		return models.Connection{}, err
	}
	return s.insert(ctx, spec, name, values, actor)
}

func (s *Service) insert(ctx context.Context, spec TypeSpec, name string, values map[string]string, actor *models.AccountID) (models.Connection, error) {
	raw, err := encode(values)
	if err != nil {
		return models.Connection{}, err
	}
	now := time.Now()
	c := models.Connection{ID: models.NewConnectionID(), Type: spec.Type, Name: name, Config: raw, CreatedAt: now, UpdatedAt: now}
	wctx := context.WithoutCancel(ctx)
	if err := s.db.InsertConnection(wctx, c); err != nil {
		return models.Connection{}, err
	}
	return c, s.events.Write(wctx, events.Entry{
		Type:      models.EventConnectionCreated,
		Text:      "Connection created: " + name + " (" + spec.Label() + ")",
		AccountID: actor,
		Details:   map[string]any{"id": c.ID, "type": spec.Type, "name": name, "config": publicDetails(spec, values)},
	})
}

// Update stores name and config (empty secret inputs keep the stored value) and reports whether anything changed.
func (s *Service) Update(ctx context.Context, id models.ConnectionID, name string, input map[string]string, actor *models.AccountID) (bool, error) {
	c, err := s.Get(ctx, id)
	if err != nil {
		return false, err
	}
	spec, _ := Spec(c.Type)
	name, err = s.validateName(ctx, name, id)
	if err != nil {
		return false, err
	}
	stored := Values(c)
	values, changed, err := normalize(spec, stored, input)
	if err != nil {
		return false, err
	}
	if name == c.Name && len(changed) == 0 {
		return false, nil
	}
	return true, s.save(ctx, c, spec, name, stored, values, changed, actor)
}

func (s *Service) save(ctx context.Context, c models.Connection, spec TypeSpec, name string, stored, values map[string]string, changed []string, actor *models.AccountID) error {
	raw, err := encode(values)
	if err != nil {
		return err
	}
	wctx := context.WithoutCancel(ctx)
	if err := s.db.UpdateConnectionConfig(wctx, c.ID, name, raw, time.Now()); err != nil {
		return err
	}
	diff := map[string]any{}
	if name != c.Name {
		diff["name"] = map[string]string{"old": c.Name, "new": name}
	}
	for _, f := range changed {
		if fs, _ := spec.Field(f); fs.Secret {
			diff[f] = "(changed)"
		} else {
			diff[f] = map[string]string{"old": stored[f], "new": values[f]}
		}
	}
	keys := make([]string, 0, len(diff))
	for k := range diff {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return s.events.Write(wctx, events.Entry{
		Type:      models.EventConnectionUpdated,
		Text:      "Connection changed: " + name + " (" + strings.Join(keys, ", ") + ")",
		AccountID: actor,
		Details:   map[string]any{"id": c.ID, "type": c.Type, "name": name, "changes": diff},
	})
}

// Delete removes a connection that nothing references.
func (s *Service) Delete(ctx context.Context, id models.ConnectionID, actor *models.AccountID) error {
	c, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	us, err := s.Usages(ctx)
	if err != nil {
		return err
	}
	if list := us[id]; len(list) > 0 {
		labels := make([]string, len(list))
		for i, u := range list {
			labels[i] = u.Label
		}
		return exerr.New(yotto.ErrValidation, "„"+c.Name+"“ wird noch verwendet von: "+strings.Join(labels, ", ")+".").Build()
	}
	wctx := context.WithoutCancel(ctx)
	if err := s.db.DeleteConnection(wctx, id); err != nil {
		return err
	}
	s.mu.Lock()
	if l := s.logins[id]; l != nil {
		l.cancel()
		delete(s.logins, id)
	}
	s.mu.Unlock()
	return s.events.Write(wctx, events.Entry{
		Type:      models.EventConnectionDeleted,
		Text:      "Connection deleted: " + c.Name + " (" + c.Type.Description() + ")",
		AccountID: actor,
		Details:   map[string]any{"id": c.ID, "type": c.Type, "name": c.Name},
	})
}

// GenerateGitKey replaces the SSH key of a Git connection with a new ed25519 key.
func (s *Service) GenerateGitKey(ctx context.Context, id models.ConnectionID, actor *models.AccountID) (*KeyInfo, error) {
	c, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if c.Type != models.ConnectionTypeGit {
		return nil, exerr.New(yotto.ErrValidation, "Nur Git-Verbindungen haben einen SSH-Key.").Build()
	}
	key, err := NewSSHKey()
	if err != nil {
		return nil, err
	}
	values := Values(c)
	old, _ := PublicKeyOf(values["ssh_key"])
	values["ssh_key"] = key
	raw, err := encode(values)
	if err != nil {
		return nil, err
	}
	info, err := PublicKeyOf(key)
	if err != nil {
		return nil, err
	}
	wctx := context.WithoutCancel(ctx)
	if err := s.db.UpdateConnectionConfig(wctx, c.ID, c.Name, raw, time.Now()); err != nil {
		return nil, err
	}
	details := map[string]any{"id": c.ID, "name": c.Name, "fingerprint": info.Fingerprint}
	if old != nil {
		details["replaced"] = old.Fingerprint
	}
	return info, s.events.Write(wctx, events.Entry{
		Type:      models.EventConnectionKey,
		Text:      "SSH key generated for " + c.Name + ": " + info.Fingerprint,
		AccountID: actor,
		Details:   details,
	})
}

// NewGitRecord builds (without storing) a Git connection from existing values, e.g. for a settings migration;
// the name gets a number appended if it is taken.
func (s *Service) NewGitRecord(ctx context.Context, name string, cfg GitConfig) (models.Connection, error) {
	base := name
	for i := 2; ; i++ {
		ex, err := s.db.GetConnectionByName(ctx, name)
		if err != nil {
			return models.Connection{}, err
		}
		if ex == nil {
			break
		}
		name = base + " " + strconv.Itoa(i)
	}
	values := map[string]string{}
	for k, v := range map[string]string{"remote": cfg.Remote, "branch": cfg.Branch, "ssh_key": strings.TrimSpace(cfg.SSHKey)} {
		if v != "" {
			values[k] = v
		}
	}
	raw, err := encode(values)
	if err != nil {
		return models.Connection{}, err
	}
	now := time.Now()
	return models.Connection{ID: models.NewConnectionID(), Type: models.ConnectionTypeGit, Name: name, Config: raw, CreatedAt: now, UpdatedAt: now}, nil
}

// command prepares a process for a connection test: killed with its group on ctx end, inherited environment.
func (s *Service) command(ctx context.Context, dir string, program string, args ...string) *cmdext.CommandRunner {
	return cmdext.Runner(program).Args(args).Context(ctx).KillProcessGroup().InheritEnv().Dir(dir).Timeout(45 * time.Second)
}
