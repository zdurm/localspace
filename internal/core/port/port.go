// Package port allocates host ports from the configured range. An allocation is recorded in state per
// owner and name, so a workspace keeps its ports across restarts.
package port

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"iter"
	"net"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/sanlilab/localspace/internal/contract"
	"github.com/sanlilab/localspace/internal/core/state"
	"github.com/sanlilab/localspace/internal/core/state/db"
)

// DefaultRange is used when machine settings name no ports.
const DefaultRange = "20000-29999"

// ParseRange reads a "lo-hi" range; empty means [DefaultRange].
func ParseRange(s string) (int, int, error) {
	if s == "" {
		s = DefaultRange
	}

	loText, hiText, found := strings.Cut(s, "-")
	lo, loErr := strconv.Atoi(strings.TrimSpace(loText))
	hi, hiErr := strconv.Atoi(strings.TrimSpace(hiText))

	if !found || loErr != nil || hiErr != nil || lo < 1 || hi > contract.MaxPort || lo > hi {
		return 0, 0, contract.Errorf(contract.Invalid, "ports %q must be a range such as %s", s, DefaultRange)
	}

	return lo, hi, nil
}

// Allocate returns the port recorded for owner and name, or records and returns the lowest port in [lo, hi] that
// no one holds in state and that is free on both loopback addresses right now.
func Allocate(ctx context.Context, store *state.Store, owner, name string, lo, hi int) (int, error) {
	return Reserve(ctx, store, Want{Owner: owner, Name: name}, lo, hi)
}

// Want is a port a caller needs for owner and name, kept in state.
type Want struct {
	Owner, Name string
	// Prefer is tried before the range when no port is recorded, or the recorded one is lost; zero asks for none.
	// It may lie outside the range, as the proxy's configured ports do.
	Prefer int
	// Recheck asks whether the recorded port is still free and records another one when something else took it.
	// Only for an owner that is not running: while it runs, its own port looks busy.
	Recheck   bool
	Published bool
}

// Reserve returns the port recorded for w, or records and returns the first port that no one holds in state and
// that is free on both loopback addresses right now: w.Prefer, else the lowest in [lo, hi]. Nothing free fails
// with unavailable, naming the range.
func Reserve(ctx context.Context, store *state.Store, w Want, lo, hi int) (int, error) {
	var port int
	available := Free
	if w.Published {
		available = FreePublished
	}

	err := store.Tx(ctx, func(q *db.Queries) error {
		existing, err := q.GetPort(ctx, db.GetPortParams{Owner: w.Owner, Name: w.Name})

		switch {
		case err == nil && (!w.Recheck || available(ctx, int(existing))):
			port = int(existing)

			return nil
		case err == nil:
			if err = q.DeletePort(ctx, db.DeletePortParams{Owner: w.Owner, Name: w.Name}); err != nil {
				return fmt.Errorf("forget port of %s/%s: %w", w.Owner, w.Name, err)
			}
		case !errors.Is(err, sql.ErrNoRows):
			return fmt.Errorf("read port of %s/%s: %w", w.Owner, w.Name, err)
		}

		taken, err := q.ListPorts(ctx)
		if err != nil {
			return fmt.Errorf("read ports: %w", err)
		}

		held := make(map[int64]bool, len(taken))
		for _, p := range taken {
			held[p] = true
		}

		for p := range candidates(w.Prefer, lo, hi) {
			if held[int64(p)] || !available(ctx, p) {
				continue
			}

			if err = q.InsertPort(ctx, db.InsertPortParams{Port: int64(p), Owner: w.Owner, Name: w.Name}); err != nil {
				return fmt.Errorf("record port %d: %w", p, err)
			}

			port = p

			return nil
		}

		return contract.Errorf(contract.Unavailable, "no free port in %d-%d for %s", lo, hi, w.Name)
	})

	return port, err
}

// candidates are the ports to try in order: prefer, then lo to hi.
func candidates(prefer, lo, hi int) iter.Seq[int] {
	return func(yield func(int) bool) {
		if prefer > 0 && !yield(prefer) {
			return
		}

		for p := lo; p <= hi; p++ {
			if !yield(p) {
				return
			}
		}
	}
}

// Free reports whether port is free on loopback: nothing answers on 127.0.0.1 or ::1, and both can be bound (::1
// where the machine has IPv6). Binding alone is not enough on macOS, where 127.0.0.1 can be bound beside a listener
// on the wildcard address (0.0.0.0 or ::), which then answers on loopback in place of the service given the port.
func Free(ctx context.Context, port int) bool { return free(ctx, port, false) }

// FreePublished permits privileged ports published by the container daemon.
func FreePublished(ctx context.Context, port int) bool { return free(ctx, port, true) }

func free(ctx context.Context, port int, published bool) bool {
	if answers(ctx, "127.0.0.1", port) || answers(ctx, "::1", port) {
		return false
	}

	var lc net.ListenConfig

	l4, err := lc.Listen(ctx, "tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return published && port < 1024 && errors.Is(err, syscall.EACCES)
	}

	defer func() { _ = l4.Close() }()

	l6, err := lc.Listen(ctx, "tcp6", net.JoinHostPort("::1", strconv.Itoa(port)))
	if err != nil {
		return errors.Is(err, syscall.EADDRNOTAVAIL) || errors.Is(err, syscall.EAFNOSUPPORT)
	}

	_ = l6.Close()

	return true
}

// dialTimeout bounds a connection attempt on loopback, where a closed port refuses at once.
const dialTimeout = 250 * time.Millisecond

// answers reports whether something accepts a connection on host:port.
func answers(ctx context.Context, host string, port int) bool {
	d := net.Dialer{Timeout: dialTimeout}

	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return false
	}

	_ = conn.Close()

	return true
}
