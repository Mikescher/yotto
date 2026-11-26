// Package notify sends SimpleCloudNotifier messages through the job queue and tracks the ok/failing state of jobs,
// schedules and modules, notifying only when a state changes.
package notify

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"
	"time"

	"yotto/db"
	"yotto/models"
	"yotto/services/connections"
	"yotto/services/events"
	"yotto/services/httpx"
	"yotto/services/jobs"
	"yotto/services/overview"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

// SCN channels of the legacy scripts plus yotto's own.
const (
	ChannelDownload = "YT-DL"
	ChannelTVC      = "YT-TVC"
	ChannelYotto    = "YOTTO"
)

const (
	PoolNotify = "notify"
	TypeSend   = "notify.send"

	DefaultOverdueIntervals = 2
	titleLimit              = 120
	contentLimit            = 2000
)

type Config struct {
	// SendRetry for one notify.send job; zero = 6 attempts from 5 s to 2 min (~5 min in total).
	SendRetry httpx.Backoff
	// CheckInterval of the overdue check; zero = 5 min.
	CheckInterval time.Duration
	// StartDelay before the first overdue check, so the scheduler can queue missed runs first; zero = 2 min.
	StartDelay time.Duration
}

type Service struct {
	db     *db.Database
	events *events.Service
	jobs   *jobs.Service
	conns  *connections.Service
	conf   Config
	now    func() time.Time

	// serialises the read-modify-write of status states
	statusMu sync.Mutex

	sendJob *jobs.Type[SendParams]
}

func New(d *db.Database, ev *events.Service, j *jobs.Service, conns *connections.Service, conf Config) *Service {
	if conf.SendRetry.Attempts == 0 {
		conf.SendRetry = httpx.Backoff{Attempts: 6, Initial: 5 * time.Second, Max: 2 * time.Minute}
	}
	if conf.CheckInterval <= 0 {
		conf.CheckInterval = 5 * time.Minute
	}
	if conf.StartDelay <= 0 {
		conf.StartDelay = 2 * time.Minute
	}
	s := &Service{db: d, events: ev, jobs: j, conns: conns, conf: conf, now: time.Now}
	s.registerJobs(j)
	j.SetFinishHook(s.jobFinished)
	conns.RegisterUsage(s.usages)
	return s
}

// Notification is one SCN message.
type Notification struct {
	// Channel "" = the connection's default channel.
	Channel  string
	Title    string
	Content  string
	Priority *int
	// Key identifies the notification: the same key gives the same SCN message id, so the server drops a repeated
	// send. Default: derived from channel, title and content.
	Key        string
	PlaylistID *models.PlaylistID
}

type SendParams struct {
	Channel    string             `json:"channel,omitempty"`
	Title      string             `json:"title"`
	Content    string             `json:"content,omitempty"`
	Priority   *int               `json:"priority,omitempty"`
	MessageID  string             `json:"msgId"`
	PlaylistID *models.PlaylistID `json:"playlist,omitempty"`
}

// MessageID derives the deterministic SCN message id of a notification key.
func MessageID(key string) string {
	sum := sha256.Sum256([]byte("yotto|" + key))
	return hex.EncodeToString(sum[:16])
}

// Send queues a notify.send job; delivery, retries and dry-run are handled there.
func (s *Service) Send(ctx context.Context, n Notification, o jobs.Options) (models.Job, error) {
	key := n.Key
	if key == "" {
		key = n.Channel + "\x00" + n.Title + "\x00" + n.Content
	}
	if o.Trigger == "" && o.Parent == nil {
		o.Trigger = models.JobTriggerSystem
	}
	j, _, err := s.sendJob.Enqueue(ctx, SendParams{
		Channel:    n.Channel,
		Title:      httpx.Shorten(n.Title, titleLimit),
		Content:    httpx.Shorten(n.Content, contentLimit),
		Priority:   n.Priority,
		MessageID:  MessageID(key),
		PlaylistID: n.PlaylistID,
	}, o)
	return j, err
}

func (s *Service) registerJobs(j *jobs.Service) {
	j.RegisterPool(jobs.Pool{Name: PoolNotify, Label: "Benachrichtigungen", DefaultParallelism: 1})
	s.sendJob = jobs.Register(j, jobs.Definition[SendParams]{
		Type:  TypeSend,
		Label: "Benachrichtigung senden",
		Pool:  PoolNotify,
		Describe: func(ctx context.Context, p SendParams) (jobs.Meta, error) {
			title := p.Title
			if p.Channel != "" {
				title = "[" + p.Channel + "] " + title
			}
			return jobs.Meta{Key: TypeSend + ":" + p.MessageID, Title: httpx.Shorten(title, 80), PlaylistID: p.PlaylistID}, nil
		},
		Run: s.runSend,
	})
}

// ConnectionID is the SCN connection chosen in the settings, "" if none.
func (s *Service) ConnectionID(ctx context.Context) (models.ConnectionID, error) {
	v, _, err := s.db.GetSetting(ctx, models.SettingNotifyConnection)
	return models.ConnectionID(strings.TrimSpace(v)), err
}

func (s *Service) runSend(ctx context.Context, r *jobs.Run, p SendParams) error {
	id, err := s.ConnectionID(ctx)
	if err != nil {
		return err
	}
	if id == "" {
		return jobs.Skip("keine SCN-Verbindung gewählt (Einstellungen → Benachrichtigungen)")
	}
	conn, err := s.conns.Get(ctx, id)
	if err != nil {
		return err
	}
	cfg, err := connections.Decode[connections.SCNConfig](conn, models.ConnectionTypeSCN)
	if err != nil {
		return err
	}
	ch := p.Channel
	if ch == "" {
		ch = cfg.Channel
	}
	sender := cfg.SenderName
	if sender == "" {
		sender = connections.DefaultSenderName
	}
	r.Logf("Kanal %s, Verbindung „%s“, Nachricht-ID %s", orDefault(ch), conn.Name, p.MessageID)
	r.Logf("Titel: %s", p.Title)
	if p.Content != "" {
		r.Logf("Inhalt: %s", p.Content)
	}
	if r.DryRun(ctx) {
		r.Logf("Dry-Run: nicht gesendet")
		r.SetResult("Dry-Run, nicht gesendet")
		return nil
	}

	msg := connections.SCNMessage{Title: p.Title, Content: p.Content, Channel: ch, SenderName: sender, Priority: p.Priority, MessageID: p.MessageID}
	retry := s.conf.SendRetry
	retry.Retryable = connections.SCNRetryable
	retry.OnRetry = func(attempt int, wait time.Duration, err error) {
		r.Warnf("Versuch %d fehlgeschlagen (%s), neuer Versuch in %s", attempt, connections.Explain(models.ConnectionTypeSCN, err), wait.Round(time.Second))
	}
	var suppressed bool
	err = retry.Do(ctx, func(ctx context.Context) error {
		resp, err := s.conns.SendSCN(ctx, cfg, msg)
		suppressed = resp.SuppressSend
		return err
	})
	if err != nil {
		return exerr.Wrap(err, connections.Explain(models.ConnectionTypeSCN, err)).Build()
	}
	if suppressed {
		r.SetResult("schon gesendet")
	} else {
		r.SetResult("gesendet")
	}
	return nil
}

func orDefault(ch string) string {
	if ch == "" {
		return "(Standard)"
	}
	return ch
}

func (s *Service) usages(ctx context.Context) ([]connections.Usage, error) {
	id, err := s.ConnectionID(ctx)
	if err != nil || id == "" {
		return nil, err
	}
	return []connections.Usage{{ConnectionID: id, Label: "Benachrichtigungen", Href: "/admin/settings#notify"}}, nil
}

// Problems warns when no SCN connection is chosen: failures would go unnoticed.
func (s *Service) Problems(ctx context.Context) ([]overview.Problem, error) {
	id, err := s.ConnectionID(ctx)
	if err != nil || id != "" {
		return nil, err
	}
	return []overview.Problem{{
		State: overview.CellWarn, Kind: "Benachrichtigung", Title: "Keine SCN-Verbindung gewählt",
		Detail: "Fehler und überfällige Zeitpläne werden nicht gemeldet (Einstellungen → Benachrichtigungen)", Href: "/admin/settings#notify",
	}}, nil
}
