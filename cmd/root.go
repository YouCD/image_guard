package cmd

import (
	"context"
	"fmt"
	"os"

	"image_guard/guard"

	"github.com/spf13/cobra"
	"github.com/youcd/toolkit/log"
)

//nolint:gochecknoglobals // cobra 持久标志绑定与命令名, 包级共享无法避免
var (
	Name       = "image_guard"
	schedule   string
	containers []string
)

//nolint:gochecknoinits // cobra 子命令注册只能在 init 中完成
func init() {
	log.Init(nil)
	log.SetLogLevel("info")
	rootCmd.AddCommand(versionCmd)
	rootCmd.PersistentFlags().StringVarP(&schedule, "schedule", "s", "0 */1 * * *", "cron schedule")
	rootCmd.PersistentFlags().StringSliceVarP(&containers, "containers", "c", containers, "watch containers")
}

// rootCmd represents the base command when called without any subcommands
var rootCmd = &cobra.Command{
	Use:   Name,
	Short: Name + "watch container image update",

	Run: func(ctx *cobra.Command, _ []string) {
		go guard.Pipe(ctx.Context(), containers)
		guard.CronScheduling(schedule, containers)
		fmt.Println("image_guard is running...")
		select {}
	},
}

func Execute() {
	if err := rootCmd.Execute(); err != nil {
		log.WithCtx(context.Background()).Error(err)
		os.Exit(1)
	}
}
