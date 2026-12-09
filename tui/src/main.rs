//! WhatsApp in your terminal: the ratatui frontend. The WhatsApp connection
//! lives in whatsapp-backend (Go, whatsmeow), a service that keeps running
//! without the TUI. This connects to its socket, ./backend.sock, starting it
//! first if needed, and talks JSON lines with it (see internal/ipc in the Go code).

mod app;
mod ui;

use std::env;
use std::io::{self, BufRead, BufReader, Write};
use std::os::unix::net::UnixStream;
use std::os::unix::process::CommandExt;
use std::path::PathBuf;
use std::process::{Command, ExitCode, Stdio};
use std::sync::mpsc::{self, Sender};
use std::thread;
use std::time::Duration;

use ratatui::crossterm::event::{
    self, DisableBracketedPaste, DisableMouseCapture, EnableBracketedPaste, EnableMouseCapture,
};
use ratatui::crossterm::execute;
use ratatui_image::picker::Picker;

use app::{App, AppEvent};

const VERSION: &str = match option_env!("WHATSAPP_TUI_VERSION") {
    Some(v) => v,
    None => "dev",
};

/// The backend's socket, in the data folder (the working directory).
const SOCKET: &str = "backend.sock";

const HELP: &str = "WhatsApp in your terminal.

Usage: whatsapp-tui [--debug] [--stop] [--version] [--help]

On first start a QR code is shown: scan it in WhatsApp under Linked Devices.
Session, chat history, media and the log (.log) are kept in the current folder.

The WhatsApp connection runs in whatsapp-backend, which keeps running after
you quit, so messages keep arriving (with desktop notifications). It is
started if it is not running: found next to this program, on PATH, or at
$WHATSAPP_BACKEND.

Options:
  --debug    start the backend with debug details, including message text, in the log
  --stop     stop the backend and exit
  --version  print the version and exit
  --help     show this help
";

fn main() -> ExitCode {
    let mut debug = false;
    for arg in env::args().skip(1) {
        match arg.trim_start_matches('-') {
            "version" => {
                println!("whatsapp-tui {VERSION}");
                return ExitCode::SUCCESS;
            }
            "help" | "h" => {
                print!("{HELP}");
                return ExitCode::SUCCESS;
            }
            "debug" => debug = true,
            "stop" => return stop(),
            _ => {
                eprint!("Unknown option {arg}\n\n{HELP}");
                return ExitCode::from(2);
            }
        }
    }

    let stream = match connect(debug) {
        Ok(s) => s,
        Err(e) => {
            eprintln!("Error: {e}");
            return ExitCode::FAILURE;
        }
    };
    let (tx, rx) = mpsc::channel();
    let writer = match start_reader(&stream, &tx) {
        Ok(w) => w,
        Err(e) => {
            eprintln!("Error: {e}");
            return ExitCode::FAILURE;
        }
    };

    let mut terminal = ratatui::init();
    let _ = execute!(io::stdout(), EnableMouseCapture, EnableBracketedPaste);
    // Asks the terminal for its graphics protocol and font size: after raw
    // mode is on and before anything else reads terminal input.
    let picker = Picker::from_query_stdio().unwrap_or_else(|_| Picker::halfblocks());
    let term_tx = tx.clone();
    thread::spawn(move || {
        while let Ok(e) = event::read() {
            if term_tx.send(AppEvent::Term(e)).is_err() {
                return;
            }
        }
    });

    let mut app = App::new(writer, picker);
    let result = loop {
        let r = app.run(&mut terminal, &rx);
        if r.is_err() || !app.backend_gone {
            break r;
        }
        // The backend stopped (logged out or restarted): connect again,
        // starting it if needed.
        app.flash("Backend stopped, reconnecting…");
        let _ = terminal.draw(|f| ui::draw(f, &app));
        match connect(debug).and_then(|s| start_reader(&s, &tx)) {
            Ok(w) => app.reconnected(w),
            Err(e) => break Err(e),
        }
    };

    let _ = execute!(io::stdout(), DisableMouseCapture, DisableBracketedPaste);
    ratatui::restore();
    if let Err(e) = result {
        eprintln!("Error: {e}");
        return ExitCode::FAILURE;
    }
    ExitCode::SUCCESS
}

/// Connects to the backend, starting it first if it is not running.
fn connect(debug: bool) -> io::Result<UnixStream> {
    if let Ok(s) = UnixStream::connect(SOCKET) {
        return Ok(s);
    }
    let backend = backend_path();
    // Its own process group: Ctrl+C in this terminal must not stop it.
    let mut child = Command::new(&backend)
        .args(debug.then_some("--debug"))
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::null())
        .process_group(0)
        .spawn()
        .map_err(|e| io::Error::other(format!("could not start {}: {e}", backend.display())))?;
    for _ in 0..100 {
        thread::sleep(Duration::from_millis(100));
        if let Ok(s) = UnixStream::connect(SOCKET) {
            return Ok(s);
        }
        if let Ok(Some(status)) = child.try_wait() {
            return Err(io::Error::other(format!(
                "whatsapp-backend exited ({status}), see ./.log"
            )));
        }
    }
    Err(io::Error::other(
        "whatsapp-backend did not start listening, see ./.log",
    ))
}

/// Forwards the backend's events to tx until the connection ends, and returns
/// the writing half.
fn start_reader(stream: &UnixStream, tx: &Sender<AppEvent>) -> io::Result<Box<dyn Write>> {
    let lines = BufReader::new(stream.try_clone()?).lines();
    let tx = tx.clone();
    thread::spawn(move || {
        for line in lines.map_while(Result::ok) {
            if let Ok(e) = serde_json::from_str(&line)
                && tx.send(AppEvent::Backend(e)).is_err()
            {
                return;
            }
        }
        let _ = tx.send(AppEvent::BackendGone);
    });
    Ok(Box::new(stream.try_clone()?))
}

/// Asks a running backend to stop and waits until it has.
fn stop() -> ExitCode {
    let Ok(mut s) = UnixStream::connect(SOCKET) else {
        eprintln!("whatsapp-backend is not running here");
        return ExitCode::FAILURE;
    };
    if let Err(e) = s.write_all(b"{\"cmd\":\"shutdown\"}\n") {
        eprintln!("Error: {e}");
        return ExitCode::FAILURE;
    }
    for _ in 0..100 {
        thread::sleep(Duration::from_millis(100));
        if UnixStream::connect(SOCKET).is_err() {
            println!("whatsapp-backend stopped");
            return ExitCode::SUCCESS;
        }
    }
    eprintln!("Error: whatsapp-backend did not stop");
    ExitCode::FAILURE
}

/// $WHATSAPP_BACKEND, else whatsapp-backend next to this program, else on PATH.
fn backend_path() -> PathBuf {
    if let Some(p) = env::var_os("WHATSAPP_BACKEND") {
        return p.into();
    }
    if let Ok(exe) = env::current_exe() {
        let p = exe.with_file_name("whatsapp-backend");
        if p.exists() {
            return p;
        }
    }
    "whatsapp-backend".into()
}
