package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/origin-realm/origin/world/earth"
)

var clockPublicationTestHook func(string) error

func executeV3Clock(r earth.Runner, c command, stderr io.Writer) (earth.V3ClockRun, error) {
	if c.name == "replay-v3-c-stable-clock" {
		if c.seaLedger != "" {
			return r.RecordV3ClockSeaLedger(c.seaLedger)
		}
		return r.ReplayV3Clock()
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	options := earth.V3ClockOptions{
		CapsuleDirectory: c.capsuleOut,
		CapsuleEvery:     c.capsuleEvery,
		StateWitnessFile: c.stateLedger,
		PublicationHook:  clockPublicationTestHook,
		Prepared: func(path, sha256 string) error {
			_, err := fmt.Fprintf(stderr, "[earth clock] prepared SHA-256 %s  %s\n", sha256, path)
			return err
		},
		Published: func(path, sha256 string) {
			fmt.Fprintf(stderr, "[earth clock] SHA-256 %s  %s\n", sha256, path)
		},
	}
	if c.name == "resume-v3-c-stable-clock" {
		return r.ResumeV3Clock(ctx, c.static, c.capsule, c.capsuleSHA, c.until, options)
	}
	return r.AdvanceV3Clock(ctx, c.until, options)
}
