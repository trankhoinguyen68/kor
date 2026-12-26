package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/omelas-tech/kor/internal/index"
	"github.com/omelas-tech/kor/internal/store"
)

// runTTL manages TTL policies. kord applies them on its own, every few minutes.
//
//	kor ttl apply -file firestore.indexes.json   the policies of a project
//	kor ttl set -collection sessions -field expiresAt
//	kor ttl drop -collection sessions
//	kor ttl list
func runTTL(args []string) {
	if len(args) == 0 {
		fatal("usage: kor ttl <apply|set|drop|list> [flags]")
	}
	fs := flag.NewFlagSet("ttl "+args[0], flag.ExitOnError)
	dsn := fs.String("pg-dsn", os.Getenv("KORD_PG_DSN"), "PostgreSQL DSN (required)")
	file := fs.String("file", "firestore.indexes.json", "apply: Firestore index configuration")
	collection := fs.String("collection", "", "set, drop: collection id")
	field := fs.String("field", "", "set: the timestamp field a document expires at")
	_ = fs.Parse(args[1:])

	ctx := context.Background()
	var policies []store.TTLPolicy
	switch args[0] {
	case "apply":
		f, err := os.Open(*file)
		if err != nil {
			fatal("open %s: %v", *file, err)
		}
		defer f.Close()
		found, err := index.ParseTTL(f)
		if err != nil {
			fatal("%v", err)
		}
		for _, p := range found {
			policies = append(policies, store.TTLPolicy(p))
		}
	case "set":
		if *collection == "" || *field == "" {
			fatal("kor ttl set needs -collection and -field")
		}
		policies = []store.TTLPolicy{{CollectionID: *collection, Field: *field}}
	case "drop", "list":
	default:
		fatal("unknown ttl command %q", args[0])
	}

	s := openAdminStore(ctx, *dsn)
	defer s.Close()
	for _, p := range policies {
		if err := s.SetTTL(ctx, p); err != nil {
			fatal("%v", err)
		}
	}
	if args[0] == "drop" {
		had, err := s.DropTTL(ctx, *collection)
		if err != nil {
			fatal("%v", err)
		}
		if !had {
			fatal("no TTL policy on %q", *collection)
		}
	}
	all, err := s.TTLPolicies(ctx)
	if err != nil {
		fatal("%v", err)
	}
	for _, p := range all {
		fmt.Printf("TTL   %-28s %s\n", p.CollectionID, p.Field)
	}
	fmt.Printf("%d TTL policies\n", len(all))
}

// runHealth asks kord whether it can serve; container images have no curl.
func runHealth(args []string) {
	fs := flag.NewFlagSet("health", flag.ExitOnError)
	url := fs.String("url", "http://127.0.0.1:6566/healthz", "kord's health address")
	_ = fs.Parse(args)
	c := http.Client{Timeout: 5 * time.Second}
	res, err := c.Get(*url)
	if err != nil {
		fatal("%v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		fatal("kord answered %s", res.Status)
	}
}
