package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	os.Exit(run(os.Args[1:], os.LookupEnv, os.Stdout, os.Stderr))
}

func run(args []string, lookup func(string) (string, bool), stdout, stderr io.Writer) int {
	config, err := parseConfig(args, lookup)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			if usageErr := writeUsage(stderr); usageErr != nil {
				return 1
			}
			return 0
		}
		_, _ = fmt.Fprintf(stderr, "loadtest configuration error: %v\n", err)
		return 2
	}
	body, err := readBodyFile(config.BodyFile)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "loadtest body error: %v\n", err)
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	summary := runLoadTest(ctx, config, body)
	if err := writeReport(stdout, config, summary); err != nil {
		_, _ = fmt.Fprintf(stderr, "loadtest report error: %v\n", err)
		return 1
	}
	if summary.Completed != config.Requests || summary.Failed != 0 {
		return 1
	}
	return 0
}

func writeUsage(writer io.Writer) error {
	_, err := fmt.Fprintln(writer, `Usage: media2api-loadtest [flags]

Send a bounded-concurrency HTTP workload to a running Media2API endpoint.

Flags:
  -url URL                         target URL (default http://127.0.0.1:8080/v1/jobs)
  -method METHOD                   HTTP method (default POST)
  -token VALUE                     raw client key; Authorization uses Bearer
  -auth-header NAME                header receiving -token (default Authorization)
  -body-file PATH                  request body file
  -content-type VALUE              Content-Type (default application/json)
  -requests N                      planned request count (default 100)
  -concurrency N                   maximum in-flight requests (default 10)
  -timeout DURATION                per-request timeout (default 30s)
  -header 'Name: value'            additional header; repeatable
  -max-response-bytes N            response limit per request
  -report FORMAT                   text or json (default text)`)
	return err
}
