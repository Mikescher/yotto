package db

import (
	"context"
	"sync/atomic"
	"time"

	"git.blackforestbytes.com/BlackForestBytes/goext/sq"
)

type timingKeyType struct{}

// TimingKey is the gin key (and therefore context key, ginext copies gin keys into the AppContext)
// under which the timing middleware stores the *RequestTiming of a request.
var TimingKey = timingKeyType{}

type RequestTiming struct {
	Start   time.Time
	dbNanos atomic.Int64
	dbCount atomic.Int64
}

func NewRequestTiming() *RequestTiming {
	return &RequestTiming{Start: time.Now()}
}

func TimingFromContext(ctx context.Context) *RequestTiming {
	if ctx == nil {
		return nil
	}
	if v, ok := ctx.Value(TimingKey).(*RequestTiming); ok {
		return v
	}
	return nil
}

func (t *RequestTiming) AddDB(d time.Duration) {
	t.dbNanos.Add(int64(d))
	t.dbCount.Add(1)
}

func (t *RequestTiming) DBTime() time.Duration {
	return time.Duration(t.dbNanos.Load())
}

func (t *RequestTiming) DBCount() int {
	return int(t.dbCount.Load())
}

// Only statement execution is measured; scanning the result rows happens after PostQuery.
type timingLstr struct{}

func timingListener() sq.Listener {
	return timingLstr{}
}

func (timingLstr) add(ctx context.Context, start, end time.Time) {
	if t := TimingFromContext(ctx); t != nil {
		t.AddDB(end.Sub(start))
	}
}

func (timingLstr) PrePing(context.Context, sq.PrePingMeta) error { return nil }
func (timingLstr) PreTxBegin(context.Context, uint16, sq.PreTxBeginMeta) error {
	return nil
}
func (timingLstr) PreTxCommit(uint16, sq.PreTxCommitMeta) error     { return nil }
func (timingLstr) PreTxRollback(uint16, sq.PreTxRollbackMeta) error { return nil }
func (timingLstr) PreQuery(context.Context, *uint16, *string, *sq.PP, sq.PreQueryMeta) error {
	return nil
}
func (timingLstr) PreExec(context.Context, *uint16, *string, *sq.PP, sq.PreExecMeta) error {
	return nil
}

func (l timingLstr) PostPing(_ error, meta sq.PostPingMeta) {
	l.add(meta.Context, meta.Start, meta.End)
}
func (l timingLstr) PostTxBegin(_ uint16, _ error, meta sq.PostTxBeginMeta) {
	l.add(meta.Context, meta.Start, meta.End)
}
func (l timingLstr) PostTxCommit(_ uint16, _ error, meta sq.PostTxCommitMeta) {
	l.add(meta.ConstructorContext, meta.Start, meta.End)
}
func (l timingLstr) PostTxRollback(_ uint16, _ error, meta sq.PostTxRollbackMeta) {
	l.add(meta.ConstructorContext, meta.Start, meta.End)
}
func (l timingLstr) PostQuery(_ *uint16, _ string, _ string, _ sq.PP, _ error, meta sq.PostQueryMeta) {
	l.add(meta.Context, meta.Start, meta.End)
}
func (l timingLstr) PostExec(_ *uint16, _ string, _ string, _ sq.PP, _ error, meta sq.PostExecMeta) {
	l.add(meta.Context, meta.Start, meta.End)
}
