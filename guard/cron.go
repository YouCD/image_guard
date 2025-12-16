package guard

import (
	"context"

	"github.com/robfig/cron/v3"
)

func CronScheduling(schedule string, containers []string) {
	c := cron.New()
	_, _ = c.AddFunc(schedule, func() {
		ctx := context.Background()
		Pipe(ctx, containers)
	})
	c.Start()
}
