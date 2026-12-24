package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/poorants/saerok/internal/store"
	"github.com/poorants/saerok/internal/tailnet"
)

const serviceUsage = `saerok service keeps "saerok serve" running in the background, also after a restart.

  saerok service install [--port N] [--owner you@example.com] [--https]
                             set it up and start it; again to change the settings
  saerok service status      is it running, and at which address
  saerok service restart     after an upgrade
  saerok service stop        turn it off, until you start it again
  saerok service start
  saerok service uninstall   remove it; your documents stay
`

// serviceMark is in every definition written here. One without it was written
// by hand and is left alone.
const serviceMark = "Written by saerok service install"

// server is what "saerok serve" is to run with in the background.
type server struct {
	program string
	db      string
	log     string // empty where the system keeps the output itself
	port    int
	owner   string
	https   bool
}

func (s server) args() []string {
	a := []string{"serve", "--port", strconv.Itoa(s.port)}
	if s.owner != "" {
		a = append(a, "--owner", s.owner)
	}
	if s.https {
		a = append(a, "--https")
	}
	return a
}

// supervisor is what keeps programs running on this system.
type supervisor interface {
	// check says what is in the way before anything is touched.
	check() error
	// read returns the definition, or "" if there is none.
	read(ctx context.Context) (string, error)
	write(ctx context.Context, s server) error
	// start and stop also decide what happens after a restart of the system.
	start(ctx context.Context) error
	stop(ctx context.Context) error
	remove(ctx context.Context) error
	// logs tells a person where to look.
	logs() string
}

func service(ctx context.Context, args []string, db string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Print(serviceUsage)
		return nil
	}
	fl := flag.NewFlagSet("service "+args[0], flag.ContinueOnError)
	want := server{db: db}
	switch args[0] {
	case "install":
		fl.IntVar(&want.port, "port", defaultPort, "port to use")
		fl.StringVar(&want.owner, "owner", "", "the Tailscale account that owns the server, if this device is tagged")
		fl.BoolVar(&want.https, "https", false, "use the certificate Tailscale gives this device")
	case "status", "restart", "stop", "start", "uninstall":
	default:
		return fmt.Errorf("unknown command %q; see saerok service help", args[0])
	}
	if err := fl.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fl.NArg() > 0 {
		return fmt.Errorf("saerok service %s does not take %q", args[0], fl.Arg(0))
	}
	sup, err := newSupervisor()
	if err != nil {
		return err
	}
	if args[0] != "status" {
		if err := sup.check(); err != nil {
			return err
		}
	}
	old, err := sup.read(ctx)
	if err != nil {
		return err
	}
	if old != "" && !strings.Contains(old, serviceMark) {
		return errors.New("there is a Saerok service here that was set up by hand; remove it first, or keep looking after it yourself")
	}
	if args[0] == "install" {
		return installService(ctx, sup, want, old)
	}
	if old == "" {
		if args[0] == "uninstall" {
			fmt.Println("There is no Saerok service here.")
			return nil
		}
		return errors.New("there is no Saerok service here; set it up with: saerok service install")
	}
	switch args[0] {
	case "uninstall":
		if err := sup.stop(ctx); err != nil {
			return err
		}
		if err := sup.remove(ctx); err != nil {
			return err
		}
		fmt.Println("The service is gone. Your documents were not touched.")
		return nil
	case "stop":
		if err := sup.stop(ctx); err != nil {
			return err
		}
		fmt.Println("Saerok is off, and stays off until: saerok service start")
		return nil
	case "restart":
		if err := sup.stop(ctx); err != nil {
			return err
		}
		fallthrough
	case "start":
		if err := sup.start(ctx); err != nil {
			return err
		}
		return report(ctx, sup, old, 30*time.Second)
	default:
		return report(ctx, sup, old, 0)
	}
}

func installService(ctx context.Context, sup supervisor, want server, old string) error {
	// Say now what would otherwise only be in a log.
	node, err := tailnet.Self(ctx)
	if err != nil {
		return err
	}
	if node.Owner == "" && want.owner == "" {
		return errTagged
	}
	if want.https {
		if _, err := node.Certificate(ctx); err != nil {
			return err
		}
	}
	st, err := store.Open(ctx, want.db)
	if err != nil {
		return err
	}
	st.Close()
	if want.program, err = installedProgram(); err != nil {
		return err
	}
	if old != "" {
		if err := sup.stop(ctx); err != nil {
			return err
		}
	}
	if err := free(ctx, net.JoinHostPort(node.Addr.String(), strconv.Itoa(want.port))); err != nil {
		if old != "" {
			sup.start(ctx) // as it was
		}
		return fmt.Errorf("%w\nAnother saerok serve may be running. Stop it, or choose another port with --port", err)
	}
	if err := sup.write(ctx, want); err != nil {
		return err
	}
	if err := sup.start(ctx); err != nil {
		return err
	}
	text, err := sup.read(ctx)
	if err != nil {
		return err
	}
	if err := report(ctx, sup, text, 30*time.Second); err != nil {
		return err
	}
	fmt.Println("Database:", want.db)
	return nil
}

// free waits a little for a stopped server to let go of its port.
func free(ctx context.Context, addr string) error {
	for i := 0; ; i++ {
		l, err := net.Listen("tcp", addr)
		if err == nil {
			return l.Close()
		}
		if i == 20 || ctx.Err() != nil {
			return err
		}
		time.Sleep(250 * time.Millisecond)
	}
}

var (
	portIn  = regexp.MustCompile(`--port\W+(?:string\W+)*(\d+)`)
	httpsIn = regexp.MustCompile(`--https\b`)
)

// report asks the server itself whether it runs, and says where it is.
func report(ctx context.Context, sup supervisor, definition string, wait time.Duration) error {
	node, err := tailnet.Self(ctx)
	if err != nil {
		return err
	}
	port, scheme := strconv.Itoa(defaultPort), "http"
	if m := portIn.FindStringSubmatch(definition); m != nil {
		port = m[1]
	}
	if httpsIn.MatchString(definition) {
		scheme = "https"
	}
	at := net.JoinHostPort(node.Addr.String(), port)
	c := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{
		// This device may not resolve its own tailnet name.
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, at)
		},
	}}
	defer c.CloseIdleConnections()
	address := fmt.Sprintf("%s://%s:%s", scheme, node.Name, port)
	for end := time.Now().Add(wait); !healthy(ctx, c, address+"/healthz"); {
		if time.Now().After(end) || ctx.Err() != nil {
			return fmt.Errorf("the service is set up, but nothing answers at %s: it is stopped, or it cannot start\n%s", address, sup.logs())
		}
		time.Sleep(500 * time.Millisecond)
	}
	fmt.Print("Saerok is running in the background.\n\n", addresses(address), "\n", sup.logs(), "\n")
	return nil
}

func healthy(ctx context.Context, c *http.Client, url string) bool {
	r, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return false
	}
	res, err := c.Do(r)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 16))
	return res.StatusCode == http.StatusOK && strings.TrimSpace(string(b)) == "ok"
}

// installedProgram is this program under the name that outlives an upgrade: a
// package manager moves the file but keeps the name on the PATH.
func installedProgram() (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	if p, err := exec.LookPath("saerok"); err == nil {
		a, errA := os.Stat(p)
		b, errB := os.Stat(self)
		if errA == nil && errB == nil && os.SameFile(a, b) {
			return filepath.Abs(p)
		}
	}
	return self, nil
}

func newSupervisor() (supervisor, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	switch runtime.GOOS {
	case "linux":
		if os.Getuid() == 0 {
			return systemd{file: "/etc/systemd/system/saerok.service", system: true}, nil
		}
		dir := filepath.Join(home, ".config")
		if d := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(d) {
			dir = d
		}
		return systemd{file: filepath.Join(dir, "systemd", "user", "saerok.service")}, nil
	case "darwin":
		return launchd{
			file: filepath.Join(home, "Library", "LaunchAgents", launchdLabel+".plist"),
			log:  filepath.Join(home, "Library", "Logs", "saerok.log"),
		}, nil
	case "windows":
		dir := os.Getenv("LOCALAPPDATA")
		if dir == "" {
			dir = filepath.Join(home, "AppData", "Local")
		}
		return scheduler{log: filepath.Join(dir, "saerok", "serve.log")}, nil
	}
	return nil, fmt.Errorf("saerok service does not know %s; keep saerok serve running with what your system has", runtime.GOOS)
}

// do runs one of the system's own programs and gives its complaint as the error.
func do(ctx context.Context, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, bytes.TrimSpace(out))
	}
	return string(out), nil
}

func readIfThere(file string) (string, error) {
	b, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return string(b), err
}

func writeFile(file, text string) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	return os.WriteFile(file, []byte(text), 0o644)
}

// systemd runs it as a service of this user, or of the system for root.
type systemd struct {
	file   string
	system bool
}

func (d systemd) ctl(ctx context.Context, args ...string) error {
	if !d.system {
		// After su, or in a session without one, systemctl needs to be told
		// where this user's systemd is.
		if os.Getenv("XDG_RUNTIME_DIR") == "" {
			os.Setenv("XDG_RUNTIME_DIR", fmt.Sprintf("/run/user/%d", os.Getuid()))
		}
		args = append([]string{"--user"}, args...)
	}
	_, err := do(ctx, "systemctl", args...)
	return err
}

func (d systemd) check() error {
	if d.system && os.Getenv("SUDO_USER") != "" && os.Getenv("SUDO_USER") != "root" {
		return errors.New("run this without sudo: the service belongs to you, and so does its database")
	}
	if _, err := os.Stat("/run/systemd/system"); err != nil {
		return errors.New("this system does not run systemd; keep saerok serve running with what it has instead")
	}
	return nil
}

func (d systemd) read(context.Context) (string, error) { return readIfThere(d.file) }

func (d systemd) write(ctx context.Context, s server) error {
	if !d.system {
		if err := linger(ctx); err != nil {
			return err
		}
	}
	if err := writeFile(d.file, unit(s, d.system)); err != nil {
		return err
	}
	return d.ctl(ctx, "daemon-reload")
}

// linger keeps this user's services running while they are signed out, and
// starts them with the system. It also brings up their systemd where no session
// has done so, as after su.
func linger(ctx context.Context) error {
	me, err := user.Current()
	if err != nil {
		return err
	}
	out, _ := do(ctx, "loginctl", "show-user", me.Username, "--property=Linger", "--value")
	if strings.TrimSpace(out) != "yes" {
		if _, err := do(ctx, "loginctl", "enable-linger"); err != nil {
			return fmt.Errorf("this system does not let you keep programs running while you are signed out. Allow it, then try again:\n  sudo loginctl enable-linger %s", me.Username)
		}
	}
	for i := 0; i < 40; i++ {
		if _, err := os.Stat("/run/user/" + me.Uid + "/bus"); err == nil {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	return nil
}

func (d systemd) start(ctx context.Context) error {
	return d.ctl(ctx, "enable", "--now", "saerok.service")
}

func (d systemd) stop(ctx context.Context) error {
	return d.ctl(ctx, "disable", "--now", "saerok.service")
}

func (d systemd) remove(ctx context.Context) error {
	if err := os.Remove(d.file); err != nil {
		return err
	}
	return d.ctl(ctx, "daemon-reload")
}

func (d systemd) logs() string {
	if d.system {
		return "Log: journalctl -u saerok"
	}
	return "Log: journalctl --user -u saerok"
}

func unit(s server, system bool) string {
	quote := func(a string) string {
		return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`).Replace(a) + `"`
	}
	var run strings.Builder
	run.WriteString(quote(s.program))
	for _, a := range s.args() {
		// In arguments, but not in the program's name, $ is a variable.
		run.WriteString(" " + strings.ReplaceAll(quote(a), "$", "$$"))
	}
	// A user's service cannot wait for the system's tailscaled; it tries again
	// until that is up.
	after, wanted, who := "", "default.target", ""
	if system {
		after = "Wants=tailscaled.service\nAfter=tailscaled.service\n"
		wanted, who = "multi-user.target", "User=root\n"
	}
	return fmt.Sprintf(`# %s; run that again to change it.
[Unit]
Description=Saerok, a knowledge base for coding agents
StartLimitIntervalSec=0
%s
[Service]
%sEnvironment=%s
ExecStart=%s
Restart=always
RestartSec=10

[Install]
WantedBy=%s
`, serviceMark, after, who, quote("SAEROK_DB="+s.db), run.String(), wanted)
}

// launchd runs it while this user is signed in to the Mac.
type launchd struct{ file, log string }

const launchdLabel = "io.github.poorants.saerok"

func (d launchd) domain() string { return fmt.Sprintf("gui/%d", os.Getuid()) }

func (d launchd) loaded(ctx context.Context) bool {
	_, err := do(ctx, "launchctl", "print", d.domain()+"/"+launchdLabel)
	return err == nil
}

func (d launchd) check() error {
	if os.Getuid() == 0 {
		return errors.New("run this without sudo: the service belongs to you, and so does its database")
	}
	return nil
}

func (d launchd) read(context.Context) (string, error) { return readIfThere(d.file) }

func (d launchd) write(_ context.Context, s server) error {
	return writeFile(d.file, plist(s, d.log))
}

func (d launchd) start(ctx context.Context) error {
	if _, err := do(ctx, "launchctl", "enable", d.domain()+"/"+launchdLabel); err != nil {
		return err
	}
	if d.loaded(ctx) {
		return nil
	}
	_, err := do(ctx, "launchctl", "bootstrap", d.domain(), d.file)
	if err != nil {
		return fmt.Errorf("%w\nYou have to be signed in at the Mac itself, not only over SSH", err)
	}
	return nil
}

func (d launchd) stop(ctx context.Context) error {
	if _, err := do(ctx, "launchctl", "disable", d.domain()+"/"+launchdLabel); err != nil {
		return err
	}
	if !d.loaded(ctx) {
		return nil
	}
	if _, err := do(ctx, "launchctl", "bootout", d.domain()+"/"+launchdLabel); err != nil && d.loaded(ctx) {
		return err
	}
	// It is only gone some time after bootout says so.
	for i := 0; d.loaded(ctx); i++ {
		if i == 40 {
			return errors.New("macOS did not stop the service")
		}
		time.Sleep(250 * time.Millisecond)
	}
	return nil
}

func (d launchd) remove(ctx context.Context) error {
	// "disabled" outlives the file; do not leave it behind.
	do(ctx, "launchctl", "enable", d.domain()+"/"+launchdLabel)
	return os.Remove(d.file)
}

func (d launchd) logs() string { return "Log: " + d.log }

func escapeXML(s string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

func plist(s server, log string) string {
	var run strings.Builder
	for _, a := range append([]string{s.program}, s.args()...) {
		run.WriteString("\n    <string>" + escapeXML(a) + "</string>")
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<!-- %s; run that again to change it. -->
<plist version="1.0">
<dict>
  <key>Label</key><string>%s</string>
  <key>ProgramArguments</key>
  <array>%s
  </array>
  <key>EnvironmentVariables</key>
  <dict><key>SAEROK_DB</key><string>%s</string></dict>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>StandardOutPath</key><string>%s</string>
  <key>StandardErrorPath</key><string>%s</string>
</dict>
</plist>
`, serviceMark, launchdLabel, run.String(), escapeXML(s.db), escapeXML(log), escapeXML(log))
}

// scheduler is Windows' Task Scheduler. A real Windows service would run as the
// system account a program that the user, and so anything the user runs, can
// replace. A task runs as the user, with no more rights than they have, and
// without a window or a stored password.
type scheduler struct{ log string }

const taskName = "Saerok"

func (scheduler) check() error {
	if !elevated() {
		return errors.New("Windows only allows this from a terminal opened with \"Run as administrator\"")
	}
	return nil
}

func (scheduler) read(ctx context.Context) (string, error) {
	out, err := exec.CommandContext(ctx, "schtasks", "/query", "/tn", taskName, "/xml").Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return "", nil // there is none
	}
	return string(out), err
}

func (d scheduler) write(ctx context.Context, s server) error {
	me, err := user.Current()
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "saerok-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	s.log = d.log
	// schtasks reads other alphabets only from UTF-16.
	u := binary.LittleEndian.AppendUint16(nil, 0xFEFF)
	for _, c := range utf16.Encode([]rune(task(s, me.Uid))) {
		u = binary.LittleEndian.AppendUint16(u, c)
	}
	file := filepath.Join(dir, "task.xml")
	if err := os.WriteFile(file, u, 0o600); err != nil {
		return err
	}
	_, err = do(ctx, "schtasks", "/create", "/tn", taskName, "/xml", file, "/f")
	return err
}

func (scheduler) start(ctx context.Context) error {
	if _, err := do(ctx, "schtasks", "/change", "/tn", taskName, "/enable"); err != nil {
		return err
	}
	_, err := do(ctx, "schtasks", "/run", "/tn", taskName)
	return err
}

func (scheduler) stop(ctx context.Context) error {
	// First, or its timer could start it again in between.
	if _, err := do(ctx, "schtasks", "/change", "/tn", taskName, "/disable"); err != nil {
		return err
	}
	_, err := do(ctx, "schtasks", "/end", "/tn", taskName)
	return err
}

func (scheduler) remove(ctx context.Context) error {
	_, err := do(ctx, "schtasks", "/delete", "/tn", taskName, "/f")
	return err
}

func (d scheduler) logs() string { return "Log: " + d.log }

// task looks every minute whether the server runs, and starts it if not:
// Windows' own "restart on failure" does not count a program that ends with an
// error as a failure.
func task(s server, sid string) string {
	args := append(s.args(), "--db", s.db, "--log", s.log)
	for i, a := range args {
		if a == "" || strings.ContainsAny(a, " \t") {
			args[i] = `"` + a + `"` // a path or an address: it has no quotes of its own
		}
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo><Description>Saerok, a knowledge base for coding agents. %s.</Description></RegistrationInfo>
  <Triggers>
    <BootTrigger><Enabled>true</Enabled></BootTrigger>
    <TimeTrigger>
      <Repetition><Interval>PT1M</Interval></Repetition>
      <StartBoundary>2026-01-01T00:00:00</StartBoundary>
      <Enabled>true</Enabled>
    </TimeTrigger>
  </Triggers>
  <Principals><Principal id="Author"><UserId>%s</UserId><LogonType>S4U</LogonType><RunLevel>LeastPrivilege</RunLevel></Principal></Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <StartWhenAvailable>true</StartWhenAvailable>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <Priority>5</Priority>
  </Settings>
  <Actions Context="Author"><Exec><Command>%s</Command><Arguments>%s</Arguments></Exec></Actions>
</Task>
`, serviceMark, sid, escapeXML(s.program), escapeXML(strings.Join(args, " ")))
}
