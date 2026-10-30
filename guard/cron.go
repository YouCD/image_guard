package guard

import (
	"context"

	"github.com/robfig/cron/v3"
	"github.com/youcd/toolkit/log"
)

func CronScheduling(schedule string, containers []string) {
	c := cron.New(cron.WithChain(cron.SkipIfStillRunning(cron.DefaultLogger)))
	if _, err := c.AddFunc(schedule, func() {
		ctx := context.Background()
		Pipe(ctx, containers)
	}); err != nil {
		log.WithCtx(context.Background()).Errorf("invalid cron schedule %q: %v", schedule, err)
		return
	}
	c.Start()
}
