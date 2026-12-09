package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	waLog "go.mau.fi/whatsmeow/util/log"

	"github.com/StarGames2025/Logger"

	"DevStarByte/internal/client"
	"DevStarByte/internal/db"
	"DevStarByte/internal/ipc"
	"DevStarByte/internal/state"
)

// Process exit codes.
const (
	exitError            = 1
	exitDBInitError      = 10
	exitDeviceStoreError = 11
	// exitLoggedOut: the session ended. A service manager or the next
	// whatsapp-tui starts the backend again, which then pairs anew.
	exitLoggedOut = 12
)

// socketPath is where frontends connect, in the data folder (the working directory).
const socketPath = "backend.sock"

// version is set at build time: -ldflags "-X main.version=1.0.0".
var version = "dev"

// maxLogSize is when .log is moved to .log.1 at startup, so it never grows past twice this.
const maxLogSize = 5 << 20

func main() {
	showVersion := flag.Bool("version", false, "print the version and exit")
	debug := flag.Bool("debug", false, "write debug details, including message text, to the log")
	flag.Usage = func() {
		fmt.Fprint(flag.CommandLine.Output(), `WhatsApp backend for whatsapp-tui: stays connected, keeps receiving
messages and shows desktop notifications, also while no TUI is open.
whatsapp-tui starts it if it is not running; it can also run as a service.

Usage: whatsapp-backend [--debug] [--version] [--help]

Frontends connect to ./backend.sock and speak JSON lines (see internal/ipc).
Session, chat history, media and the log (.log) are kept in the current folder.

Options:
`)
		flag.PrintDefaults()
	}
	flag.Parse()
	if *showVersion {
		fmt.Println("whatsapp-backend " + version)
		return
	}
	os.Exit(run(*debug))
}

// fail logs an error and also prints it, since the log file is easy to miss.
func fail(logger *Logger.Logger, code int, msg string) int {
	logger.Error(msg)
	fmt.Fprintln(os.Stderr, "Error: "+msg)
	return code
}

func run(debug bool) int {
	makePrivate()
	if fi, err := os.Stat(".log"); err == nil && fi.Size() > maxLogSize {
		os.Rename(".log", ".log.1")
	}
	// Only one backend per data folder: a second one would fight over the session.
	if c, err := net.Dial("unix", socketPath); err == nil {
		c.Close()
		fmt.Fprintln(os.Stderr, "Error: whatsapp-backend is already running in this folder")
		return exitError
	}
	os.Remove(socketPath) // left over from a crash
	// whatsmeow logs to stdout: into the log file, as there may be no terminal.
	if f, err := os.OpenFile(".log", os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600); err == nil {
		os.Stdout = f
		defer f.Close()
	}
	level := Logger.INFO
	if debug {
		level = Logger.DEBUG
	}
	logger, err := Logger.NewLogger(level, "./.log", false)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Failed to create logger: "+err.Error())
		return exitError
	}
	logger.Info("Starting WhatsApp backend " + version + "...")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Initialise SQLite-backed device store.
	logger.Info("Initialising device store...")
	container, err := sqlstore.New(ctx, "sqlite3", "file:whatsapp.db?_foreign_keys=on", waLog.Stdout("Database", "ERROR", true))
	if err != nil {
		return fail(logger, exitDBInitError, "DB init failed: "+err.Error())
	}

	// Message database is optional: without it messages are kept in memory only.
	msgStore, err := db.NewStore(logger)
	if err != nil {
		logger.Warning("Message DB init failed, messages will not be persisted: " + err.Error())
	}
	defer func() {
		msgStore.Close()
		logger.Info("Message database closed")
	}()

	deviceStore, err := container.GetFirstDevice(ctx)
	if err != nil {
		return fail(logger, exitDeviceStoreError, "Device store error: "+err.Error())
	}

	logger.Info("Creating WhatsApp client...")
	waClient := whatsmeow.NewClient(deviceStore, waLog.Stdout("Client", "ERROR", true))
	// Also emit app state events (e.g. pins) for full syncs, not only for
	// changes, so the pin order is known right after pairing.
	waClient.EmitAppStateEventsOnFullSync = true
	appState := state.New(waClient, msgStore, logger)

	// Load persisted messages before connecting, so that live and history
	// events are merged into them instead of racing with the load.
	appState.LoadPersisted(msgStore.LoadAllMessages())
	waClient.AddEventHandler(client.NewEventHandler(appState))

	srv := ipc.NewServer(appState)
	go srv.Run()
	ln, err := net.Listen("unix", socketPath)
	if err != nil {
		return fail(logger, exitError, "Listen on "+socketPath+": "+err.Error())
	}
	defer ln.Close() // also removes the socket file
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				srv.Serve(conn, conn)
			}()
		}
	}()
	logger.Info("Listening on " + socketPath)

	failed := make(chan error, 1)
	go func() {
		useLatestWAVersion(ctx, logger)
		if err := connect(ctx, waClient, appState, srv, logger); err != nil {
			failed <- err
			return
		}
		// Let the connection settle before loading chats.
		time.Sleep(2 * time.Second)
		if err := client.LoadChats(appState, ctx); err != nil {
			logger.Warning("Partial chat load: " + err.Error())
		}
		appState.Notify()
	}()
	defer func() {
		waClient.Disconnect()
		logger.Info("WhatsApp client disconnected")
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	select {
	case err := <-failed:
		return fail(logger, exitError, err.Error())
	case <-appState.LoggedOutCh():
		logger.Warning("Logged out: stopping, the next start pairs again")
		time.Sleep(time.Second) // lets connected frontends see "logged out"
		return exitLoggedOut
	case <-srv.Shutdown():
		logger.Info("Stop requested by a frontend")
	case <-sigCh:
	}
	logger.Info("WhatsApp backend shutdown complete")
	return 0
}

// useLatestWAVersion asks WhatsApp Web for its current version. WhatsApp
// rejects clients that report an outdated version (405), so this keeps pairing
// working across version bumps; on failure the built-in version is kept.
func useLatestWAVersion(ctx context.Context, logger *Logger.Logger) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	v, err := whatsmeow.GetLatestVersion(ctx, nil)
	if err != nil {
		logger.Warning("Could not fetch latest WhatsApp Web version, using built-in: " + err.Error())
		return
	}
	logger.Info("Using WhatsApp Web version " + v.String())
	store.SetWAVersion(*v)
}

// connect connects the client. Without a session it pairs: once a frontend
// is connected (it shows the QR code), and again after each timeout.
func connect(ctx context.Context, waClient *whatsmeow.Client, s *state.AppState, srv *ipc.Server, logger *Logger.Logger) error {
	if waClient.Store.ID != nil {
		logger.Info("Existing session found, reconnecting...")
		if err := waClient.Connect(); err != nil {
			return fmt.Errorf("connect failed: %w", err)
		}
		return nil
	}
	defer s.SetQR("")
	for {
		logger.Info("No session: waiting for a frontend to show the QR code...")
		srv.WaitClient()
		qrCh, err := waClient.GetQRChannel(ctx)
		if err != nil {
			return fmt.Errorf("QR channel failed: %w", err)
		}
		if err := waClient.Connect(); err != nil {
			return fmt.Errorf("connect failed: %w", err)
		}
		for evt := range qrCh {
			switch evt.Event {
			case "code":
				s.SetQR(client.QRText(evt.Code))
			case "success":
				logger.Info("QR code login successful")
				return nil
			case whatsmeow.QRChannelClientOutdated.Event:
				waClient.Disconnect()
				return fmt.Errorf("WhatsApp rejected this client as outdated (405): update go.mau.fi/whatsmeow and rebuild")
			case whatsmeow.QRChannelTimeout.Event:
				logger.Info("QR code timed out, starting over")
				waClient.Disconnect()
				s.SetQR("")
			default:
				// error or an unexpected event: pairing cannot continue.
				waClient.Disconnect()
				if evt.Error != nil {
					return fmt.Errorf("QR login failed: %s: %w", evt.Event, evt.Error)
				}
				return fmt.Errorf("QR login failed: %s", evt.Event)
			}
		}
	}
}
