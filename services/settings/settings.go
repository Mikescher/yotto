// Package settings holds the functional settings edited on the settings page; every change writes an event.
package settings

import (
	"context"
	"strconv"
	"strings"
	"sync"

	"yotto"
	"yotto/db"
	"yotto/models"
	"yotto/services/events"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"github.com/rs/zerolog/log"
)

type Kind int

const (
	KindBool Kind = iota
	KindInt
	KindText
	KindSelect
)

type Option struct {
	Value string
	Label string
}

// Field is one editable setting. Sections are rendered in registration order.
type Field struct {
	Key     models.SettingKey
	Section string
	Label   string
	Hint    string
	Kind    Kind
	Default string
	// KindInt bounds
	Min, Max int
	Unit     string
	// KindSelect choices
	Options []Option
	// LoadOptions computes the choices when the page is built or saved (e.g. connections of a type).
	LoadOptions func(ctx context.Context) ([]Option, error)
	// Validate checks a normalised value (KindText) before it is stored; its error text is shown on the page.
	Validate func(value string) error
	// Apply runs after the value was stored, e.g. to reconfigure a running service.
	Apply func(ctx context.Context, value string) error
}

type Service struct {
	db     *db.Database
	events *events.Service

	mu     sync.Mutex
	fields []Field
}

func New(d *db.Database, ev *events.Service) *Service {
	return &Service{db: d, events: ev}
}

func (s *Service) Register(f Field) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fields = append(s.fields, f)
}

func (s *Service) Fields() []Field {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Field(nil), s.fields...)
}

// ResolvedFields returns the fields with the choices of LoadOptions filled in.
func (s *Service) ResolvedFields(ctx context.Context) ([]Field, error) {
	fields := s.Fields()
	for i, f := range fields {
		if f.LoadOptions == nil {
			continue
		}
		opts, err := f.LoadOptions(ctx)
		if err != nil {
			return nil, err
		}
		fields[i].Options = opts
	}
	return fields, nil
}

// Init stores the default of every field that has no value yet.
func (s *Service) Init(ctx context.Context) error {
	for _, f := range s.Fields() {
		if _, err := s.db.InitSetting(ctx, f.Key, f.Default); err != nil {
			return exerr.Wrap(err, "failed to init setting").Str("key", string(f.Key)).Build()
		}
	}
	return nil
}

// Values returns the stored value (or default) of every field.
func (s *Service) Values(ctx context.Context) (map[models.SettingKey]string, error) {
	res := map[models.SettingKey]string{}
	for _, f := range s.Fields() {
		v, ok, err := s.db.GetSetting(ctx, f.Key)
		if err != nil {
			return nil, err
		}
		if !ok {
			v = f.Default
		}
		res[f.Key] = v
	}
	return res, nil
}

type Change struct {
	Key   string
	Label string
	Old   string
	New   string
}

// Normalize validates a raw form value for f and returns the value to store.
func (f Field) Normalize(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	switch f.Kind {
	case KindBool:
		if raw == "1" || raw == "true" || raw == "on" {
			return "true", nil
		}
		return "false", nil
	case KindInt:
		n, err := strconv.Atoi(raw)
		if err != nil || n < f.Min || (f.Max > 0 && n > f.Max) {
			msg := f.Label + ": ganze Zahl ab " + strconv.Itoa(f.Min)
			if f.Max > 0 {
				msg += " bis " + strconv.Itoa(f.Max)
			}
			return "", exerr.New(yotto.ErrValidation, msg+" erwartet.").Str("key", string(f.Key)).Build()
		}
		return strconv.Itoa(n), nil
	case KindSelect:
		for _, o := range f.Options {
			if o.Value == raw {
				return raw, nil
			}
		}
		return "", exerr.New(yotto.ErrValidation, f.Label+": unbekannte Auswahl.").Str("key", string(f.Key)).Build()
	default:
		if f.Validate != nil {
			if err := f.Validate(raw); err != nil {
				return "", exerr.New(yotto.ErrValidation, f.Label+": "+err.Error()).Str("key", string(f.Key)).Build()
			}
		}
		return raw, nil
	}
}

// Save validates all given values first, then stores the changed ones, applies them and writes one event each.
// Keys not in values keep their value.
func (s *Service) Save(ctx context.Context, values map[models.SettingKey]string, actor *models.AccountID) ([]Change, error) {
	current, err := s.Values(ctx)
	if err != nil {
		return nil, err
	}
	type pending struct {
		f   Field
		val string
	}
	fields, err := s.ResolvedFields(ctx)
	if err != nil {
		return nil, err
	}
	var todo []pending
	for _, f := range fields {
		raw, ok := values[f.Key]
		if !ok {
			continue
		}
		v, err := f.Normalize(raw)
		if err != nil {
			return nil, err
		}
		if v != current[f.Key] {
			todo = append(todo, pending{f, v})
		}
	}

	// a client that disconnects mid-save must not leave a stored value without its event
	wctx := context.WithoutCancel(ctx)
	var changes []Change
	var applyErr error
	for _, p := range todo {
		if err := s.db.SetSetting(wctx, p.f.Key, p.val); err != nil {
			return changes, err
		}
		c := Change{Key: string(p.f.Key), Label: p.f.Label, Old: p.f.display(current[p.f.Key]), New: p.f.display(p.val)}
		if err := s.WriteChangeEvent(wctx, c, actor); err != nil {
			return changes, err
		}
		changes = append(changes, c)
		if p.f.Apply != nil {
			if err := p.f.Apply(wctx, p.val); err != nil {
				log.Error().Err(err).Str("key", string(p.f.Key)).Msg("Failed to apply setting")
				if applyErr == nil {
					applyErr = err
				}
			}
		}
	}
	return changes, applyErr
}

// WriteChangeEvent records a setting change in the change log (also used for changes stored elsewhere, e.g. schedules).
func (s *Service) WriteChangeEvent(ctx context.Context, c Change, actor *models.AccountID) error {
	return s.events.Write(ctx, events.Entry{
		Type:      models.EventSettingChanged,
		Text:      "Setting changed: " + c.Label + ": " + display(c.Old) + " → " + display(c.New),
		AccountID: actor,
		Details:   map[string]any{"key": c.Key, "old": c.Old, "new": c.New},
	})
}

// display maps a select value to its label for the change log.
func (f Field) display(v string) string {
	if f.Kind == KindSelect && v != "" {
		for _, o := range f.Options {
			if o.Value == v {
				return o.Label
			}
		}
	}
	return v
}

func display(v string) string {
	switch v {
	case "":
		return "(empty)"
	case "true":
		return "on"
	case "false":
		return "off"
	default:
		return v
	}
}
