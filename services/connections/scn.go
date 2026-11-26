package connections

import (
	"context"
	"errors"
	"strings"

	"yotto"
	"yotto/services/httpx"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"git.blackforestbytes.com/BlackForestBytes/goext/scn"
)

// SCNMessage is one SimpleCloudNotifier message.
type SCNMessage struct {
	Title   string
	Content string
	// Channel "" = the key's default channel on the server.
	Channel    string
	SenderName string
	Priority   *int
	// MessageID makes retries idempotent: the server drops a second message with the same id. "" = random.
	MessageID string
}

// SCNSender delivers one message with send key key. Errors of a rejected request carry one of goext/scn's types
// (ErrAuthFailed 401, ErrQuota 403, ErrBadRequest 400, ErrInternalServerErr 500, ErrOther).
type SCNSender func(ctx context.Context, key string, m SCNMessage) (scn.MessageResponse, error)

func sendGoextSCN(ctx context.Context, key string, m SCNMessage) (scn.MessageResponse, error) {
	b := scn.New(key).Message(m.Title)
	if m.Channel != "" {
		b.Channel(m.Channel)
	}
	if m.Content != "" {
		b.Content(m.Content)
	}
	if m.SenderName != "" {
		b.SenderName(m.SenderName)
	}
	if m.Priority != nil {
		b.Priority(*m.Priority)
	}
	if m.MessageID != "" {
		b.MessageID(m.MessageID)
	}
	resp, err := b.Send(ctx)
	if err != nil {
		return resp, exerr.Wrap(err, "scn send failed").WithType(yotto.ErrExternal).Build()
	}
	return resp, nil
}

// SendSCN sends m with the key of an SCN connection's config.
func (s *Service) SendSCN(ctx context.Context, cfg SCNConfig, m SCNMessage) (scn.MessageResponse, error) {
	if strings.TrimSpace(cfg.Key) == "" {
		return scn.MessageResponse{}, exerr.New(yotto.ErrValidation, "SCN: Key fehlt.").Build()
	}
	return s.scnSender(ctx, cfg.Key, m)
}

var scnErrTypes = []exerr.ErrorType{scn.ErrAuthFailed, scn.ErrQuota, scn.ErrBadRequest, scn.ErrInternalServerErr, scn.ErrOther}

// scnError finds the goext/scn error in err's chain: its type and the server's message.
func scnError(err error) (exerr.ErrorType, string, bool) {
	if err == nil {
		return exerr.ErrorType{}, "", false
	}
	for e := exerr.FromError(err); e != nil; e = e.OriginalError {
		for _, t := range scnErrTypes {
			if e.Type == t {
				return t, e.Message, true
			}
		}
	}
	return exerr.ErrorType{}, "", false
}

// SCNRetryable reports whether a failed send is worth repeating: server and network errors, not a wrong key, an
// exhausted quota or a rejected message.
func SCNRetryable(err error) bool {
	if t, _, ok := scnError(err); ok {
		return (t == scn.ErrInternalServerErr || t == scn.ErrOther) && !errors.Is(err, context.Canceled)
	}
	return httpx.Retryable(err)
}

func explainSCN(err error) string {
	t, msg, ok := scnError(err)
	if !ok {
		return ""
	}
	detail := ""
	if msg = httpx.Shorten(strings.TrimSpace(msg), 300); msg != "" {
		detail = " (" + msg + ")"
	}
	switch t {
	case scn.ErrAuthFailed:
		return "SCN-Key ungültig."
	case scn.ErrQuota:
		return "SCN-Kontingent erschöpft."
	case scn.ErrBadRequest:
		return "SCN lehnt die Nachricht ab" + detail + "."
	case scn.ErrInternalServerErr:
		return "SCN-Serverfehler" + detail + "."
	}
	return "SCN-Fehler" + detail + "."
}
