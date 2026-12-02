package main

import (
	"flag"
	"fmt"
	"os"
	"strconv"

	"github.com/darianbr/worktree/internal/wtree"
)

func main() {
	uidText := flag.String("uid", "", "invoking user UID")
	gidText := flag.String("gid", "", "invoking user GID")
	cert := flag.String("cert", "", "TLS certificate")
	key := flag.String("key", "", "TLS private key")
	registry := flag.String("registry", "", "route registry")
	flag.Parse()

	uid, err := strconv.Atoi(*uidText)
	if err != nil || *gidText == "" || *cert == "" || *key == "" || *registry == "" {
		fmt.Fprintln(os.Stderr, "wtree-relay: uid, gid, cert, key, and registry are required")
		os.Exit(2)
	}
	gid, err := strconv.Atoi(*gidText)
	if err != nil {
		fmt.Fprintln(os.Stderr, "wtree-relay: invalid gid")
		os.Exit(2)
	}

	if err := wtree.RunRelayServer(uid, gid, *cert, *key, *registry); err != nil {
		fmt.Fprintln(os.Stderr, "wtree-relay:", err)
		os.Exit(1)
	}
}
