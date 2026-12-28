package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/poorants/saerok/internal/connector"
)

const connectorUsage = `usage: saerok connector [status | on | off | end]

Lets the Claude apps search and read the documents over the internet, and change
them if you say so. It is off
until you turn it on, here or on the "Claude apps" page of saerok serve, which
has to be running. See docs/connector.md.

  status        what it is set to, whether it can be reached, who is connected
  on            turn it on; what you leave out stays as it was
    --url NAME    the public address, such as kb.example.com
    --all         every document may be read
    --share PATH  or only what is under owner, owner/repo, owner/repo/area, … (repeat for more)
    --hide PATH   what may not be read all the same (repeat for more)
    --write yes   Claude may also write, move and delete there; no: only read (no)
    --limit KB    how much may be read in an hour (400); in a day, four times that
  off           turn it off; nobody can read from that moment
  end           end every connection, so that each has to be allowed again
  list          print the documents that may be read

  --db FILE     the database to use, before SAEROK_DB
`

// many is a flag that can be given more than once.
type many []string

func (l *many) String() string { return strings.Join(*l, ",") }

func (l *many) Set(v string) error { *l = append(*l, v); return nil }

func connectorCommand(ctx context.Context, args []string, file string) error {
	what := "status"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		what, args = args[0], args[1:]
	}
	fl := flag.NewFlagSet("connector", flag.ContinueOnError)
	fl.Usage = func() { fmt.Fprint(os.Stderr, connectorUsage) }
	var share, hide many
	fl.StringVar(&file, "db", file, "")
	address := fl.String("url", "", "")
	all := fl.Bool("all", false, "")
	write := fl.String("write", "", "")
	limit := fl.Int("limit", 0, "")
	fl.Var(&share, "share", "")
	fl.Var(&hide, "hide", "")
	if err := fl.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fl.NArg() > 0 {
		return fmt.Errorf("unexpected %q; see saerok connector --help", fl.Arg(0))
	}
	if _, err := os.Stat(file); err != nil {
		return fmt.Errorf("there is no database yet: %w", err)
	}
	s, err := connector.Open(ctx, file)
	if err != nil {
		return err
	}
	defer s.Close()
	c, problem, err := s.Settings(ctx)
	if err != nil {
		return err
	}
	switch what {
	case "run": // started by saerok serve
		return runConnector(ctx, s, c)
	case "on":
		c.On = true
		if *address != "" {
			c.URL = *address
		}
		if *all || len(share) > 0 {
			c.All, c.Share, c.Hide = *all, share, hide
		} else if len(hide) > 0 {
			c.Hide = hide
		}
		switch *write {
		case "":
		case "yes", "no":
			c.Write = *write == "yes"
		default:
			return fmt.Errorf("--write is yes or no, not %q", *write)
		}
		if *limit != 0 {
			c.Limit = *limit
		}
		if err := s.Save(ctx, c); err != nil {
			return err
		}
		if c, _, err = s.Settings(ctx); err != nil {
			return err
		}
		fmt.Printf("The connector is on for %s\n", c.URL)
		return nil
	case "off":
		c.On = false
		if err := s.Save(ctx, c); err != nil {
			return err
		}
		fmt.Println("The connector is off.")
		return nil
	case "end":
		return s.End(ctx, 0, "")
	case "list":
		d, err := s.Documents(ctx, c)
		if err != nil {
			return err
		}
		defer d.Close()
		return d.Each(ctx, func(p, _ string) error { fmt.Println(p); return nil })
	case "status":
	default:
		return fmt.Errorf("unknown %q; see saerok connector --help", what)
	}
	if !c.On {
		fmt.Println("The connector is off.")
		return nil
	}
	n, err := s.Count(ctx, c)
	if err != nil {
		return err
	}
	may := "to read only"
	if c.Write {
		may = "to read and change"
	}
	fmt.Printf("On for %s, %d documents %s, %d KB in an hour\n", c.URL, n, may, c.Limit)
	if problem != "" {
		fmt.Println("It does not run:", problem)
	} else if err := s.Reach(ctx, c); err != nil {
		fmt.Println("It cannot be reached:", err)
	}
	who, err := s.Connections(ctx)
	for _, w := range who {
		fmt.Printf("connected: %s since %s, last used %s\n", w.Who, w.Created, w.Used)
	}
	return err
}

// runConnector is a process of its own. What faces the internet has no part in
// the main server, and the documents open to read only, unless the owner lets
// Claude change them.
func runConnector(ctx context.Context, s *connector.State, c connector.Settings) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	go func() { // saerok serve holds the other end; when it is gone, so are we
		io.Copy(io.Discard, os.Stdin)
		stop()
	}()
	err := func() error {
		d, err := s.Documents(ctx, c)
		if err != nil {
			return err
		}
		defer d.Close()
		door, err := s.Door(ctx, c, d)
		if err != nil {
			return err
		}
		if door != nil {
			defer door.Close()
		}
		w, err := connector.NewWatch(c.Limit)
		if err != nil {
			return err
		}
		// Never on another address: what makes it public is chosen elsewhere.
		l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(connector.Port)))
		if err != nil {
			return err
		}
		s.Problem(ctx, "")
		return listen(ctx, l, nil, alive(connector.Handler(s, c, d, door, version, w)))
	}()
	if err != nil {
		s.Problem(context.WithoutCancel(ctx), err.Error())
	}
	return err
}

// keepConnector runs the connector as a child while it is on, and starts it
// again when the settings change or it ends.
func keepConnector(ctx context.Context, s *connector.State, db string) {
	var running connector.Settings
	var stop func()
	var ended chan struct{}
	var next time.Time
	for ; ctx.Err() == nil; pause(ctx, time.Second) {
		c, _, err := s.Settings(ctx)
		if err != nil {
			log.Print("connector: ", err)
			continue
		}
		if stop != nil {
			select {
			case <-ended:
				stop, next = nil, time.Now().Add(10*time.Second)
			default:
				if reflect.DeepEqual(c, running) {
					continue
				}
				stop()
				<-ended
				stop = nil
			}
		}
		if !reflect.DeepEqual(c, running) {
			next = time.Time{}
		}
		if running = c; !c.On || time.Now().Before(next) {
			continue
		}
		me, err := os.Executable()
		if err != nil {
			log.Print("connector: ", err)
			return
		}
		cmd := exec.CommandContext(ctx, me, "connector", "run", "--db", db)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		in, err := cmd.StdinPipe()
		if err == nil {
			err = cmd.Start()
		}
		if err != nil {
			log.Print("connector: ", err)
			next = time.Now().Add(10 * time.Second)
			continue
		}
		done := make(chan struct{})
		ended, stop = done, func() { in.Close() }
		go func() {
			if err := cmd.Wait(); err != nil && ctx.Err() == nil {
				log.Print("connector: ", err)
			}
			close(done)
		}()
	}
	if stop != nil {
		stop()
		<-ended
	}
}

func pause(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// running asks the child on this device whether it is there.
func connectorRuns(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	r, _ := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("http://127.0.0.1:%d/healthz", connector.Port), nil)
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		return false
	}
	res.Body.Close()
	return res.StatusCode == http.StatusOK
}
