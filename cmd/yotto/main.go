package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"yotto"
	"yotto/api"
	"yotto/application"

	"github.com/rs/zerolog/log"
)

const usage = `usage: yotto [command]

commands:
  serve                         start the server (default)
  reset-password [-account NAME] set a new generated password (default: first admin) and print it
`

func main() {
	conf := yotto.Conf
	yotto.Init(conf)

	cmd := "serve"
	args := os.Args[1:]
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}

	var err error
	switch cmd {
	case "serve":
		err = serve(conf)
	case "reset-password":
		err = resetPassword(conf, args)
	case "help", "-h", "--help":
		fmt.Print(usage)
		return
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", cmd, usage)
		os.Exit(2)
	}

	if err != nil {
		log.Error().Err(err).Str("command", cmd).Msg("Command failed")
		os.Exit(1)
	}
}

// shutdownGrace bounds how long a stop waits for running requests; Docker kills after 10 s.
const shutdownGrace = 5 * time.Second

func serve(conf yotto.Config) error {
	log.Info().
		Str("namespace", conf.Namespace).
		Str("version", yotto.Version).
		Str("commit", yotto.CommitHash).
		Str("dataDir", conf.DataDir).
		Str("cacheDir", conf.CacheDir).
		Bool("forceDryRun", conf.ForceDryRun).
		Msg("Starting yotto")

	ctx := context.Background()

	app, err := application.New(ctx, conf)
	if err != nil {
		return err
	}
	defer func() {
		if err := app.Stop(); err != nil {
			log.Error().Err(err).Msg("Failed to stop application")
		}
	}()

	if _, _, err := app.Auth.EnsureInitialAdmin(ctx); err != nil {
		return err
	}

	router := api.NewRouter(app)
	errChan, err := router.ListenAndServe()
	if err != nil {
		return err
	}

	if err := app.StartBackground(ctx); err != nil {
		return err
	}

	sigstop := make(chan os.Signal, 1)
	signal.Notify(sigstop, os.Interrupt, syscall.SIGTERM)

	select {
	case err := <-errChan:
		return err
	case sig := <-sigstop:
		log.Info().Str("signal", sig.String()).Msg("Stopping")
	}

	app.BeginStop()

	stopCtx, cancel := context.WithTimeout(context.Background(), shutdownGrace)
	defer cancel()

	if err := router.Stop(stopCtx); err != nil {
		log.Error().Err(err).Msg("Failed to stop router")
	}

	log.Info().Msg("Server stopped")
	return nil
}

func resetPassword(conf yotto.Config, args []string) error {
	fs := flag.NewFlagSet("reset-password", flag.ContinueOnError)
	account := fs.String("account", "", "account name (default: first admin)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	ctx := context.Background()

	app, err := application.New(ctx, conf)
	if err != nil {
		return err
	}
	defer func() { _ = app.Stop() }()

	acc, pw, err := app.Auth.ResetPassword(ctx, *account)
	if err != nil {
		return err
	}

	fmt.Printf("account:  %s\npassword: %s\n", acc.Name, pw)
	return nil
}
