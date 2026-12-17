package inngest

import (
	"time"

	"github.com/enjoydarts/sifto/api/internal/repository"
	"github.com/enjoydarts/sifto/api/internal/timeutil"
	"github.com/inngest/inngestgo"
)

func evalLabJobInvocation(ctx inngestgo.InputCtx, job, segment string, timestamp int64, period time.Duration) repository.EvalLabJobInvocation {
	invocation := repository.EvalLabJobInvocation{
		JobName: job, RunID: ctx.RunID, Segment: segment, Attempt: ctx.Attempt, StartedAt: time.Now(),
	}
	if timestamp <= 0 || period <= 0 {
		return invocation
	}
	slot := time.UnixMilli(timestamp)
	if period == 24*time.Hour {
		local := slot.In(timeutil.NowJST().Location())
		slot = time.Date(local.Year(), local.Month(), local.Day(), 3, 0, 0, 0, local.Location())
	} else {
		slot = slot.Truncate(period)
	}
	invocation.ScheduledSlot = &slot
	return invocation
}
