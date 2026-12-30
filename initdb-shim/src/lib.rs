// SPDX-License-Identifier: BSD-2-Clause
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

//! Preloaded into PostgreSQL's `initdb` in an image with no shell. glibc runs
//! `popen` and `system` through /bin/sh; these stand-ins take only the command
//! lines `initdb`, and the backend it starts, write, and run the program
//! directly. Any other line fails as it would with no shell. For each one, and
//! for each program that could not be started, one line on stderr starts with
//! `divbast-initdb: refused:`. The image's PID 1 looks for those words, since
//! `initdb` itself hides some failures and exits 0.
//!
//! A value `initdb` puts in single quotes, as it does with a setting that
//! holds a space or a comma, is one of the lines refused.

use std::ffi::{CStr, CString, c_char, c_int};
use std::io::{self, Write};
use std::os::fd::{AsRawFd, IntoRawFd, OwnedFd, RawFd};
use std::os::unix::ffi::OsStringExt;
use std::sync::{Mutex, MutexGuard, PoisonError};
use std::{env, ptr};

use libc::FILE;
use nix::errno::Errno;
use nix::fcntl::OFlag;
use nix::spawn::{PosixSpawnAttr, PosixSpawnFileActions, posix_spawn};
use nix::sys::stat::Mode;
use nix::sys::wait::{WaitStatus, waitpid};
use nix::unistd::{Pid, pipe2};

/// The image's server; the build sets the major.
const POSTGRES: &str = concat!("/usr/lib/postgresql/", env!("PG_MAJOR"), "/bin/postgres");
const LOCALE: &str = "/usr/bin/locale";
const DEV_NULL: &str = "/dev/null";
/// What every line on stderr about a program that did not run starts with.
const REFUSED: &str = "divbast-initdb: refused:";
/// What a shell that cannot be started reports: exit status 127.
const NOT_RUN: c_int = 127 << 8;

/// The streams `popen` gave out, by address, each with its program.
static STREAMS: Mutex<Vec<(usize, Pid)>> = Mutex::new(Vec::new());

#[derive(Debug, PartialEq)]
enum Redirect {
    StdinNull,
    StdoutNull,
    StderrToStdout,
}

#[derive(Debug, PartialEq)]
struct Command<'a> {
    program: &'static str,
    words: Vec<&'a str>,
    redirects: Vec<Redirect>,
}

/// Splits one word, plain or in double quotes, off the front of `text`.
fn word(text: &str) -> Option<(&str, &str)> {
    if let Some(quoted) = text.strip_prefix('"') {
        let (word, rest) = quoted.split_once('"')?;
        return (!word.contains(['$', '`', '\\', '\n'])).then_some((word, rest));
    }
    let plain = |c: char| c.is_ascii_alphanumeric() || "_-./:=,+@%".contains(c);
    let end = text.find(|c| !plain(c)).unwrap_or(text.len());
    (end > 0).then(|| text.split_at(end))
}

/// Reads a command line; `None` is a line this library does not take.
fn parse(line: &str) -> Option<Command<'_>> {
    let (mut words, mut redirects) = (Vec::new(), Vec::new());
    let mut rest = line.trim_start_matches(' ');
    while !rest.is_empty() {
        if let Some(after) = rest.strip_prefix("2>&1") {
            redirects.push(Redirect::StderrToStdout);
            rest = after;
        } else if let Some(after) = rest.strip_prefix(['<', '>']) {
            let (target, after) = word(after.trim_start_matches(' '))?;
            if target != DEV_NULL {
                return None;
            }
            redirects.push(if rest.starts_with('<') {
                Redirect::StdinNull
            } else {
                Redirect::StdoutNull
            });
            rest = after;
        } else {
            let (next, after) = word(rest)?;
            words.push(next);
            rest = after;
        }
        // Words and redirections stand apart: "a"b and 2>&1x are not taken
        if !rest.is_empty() && !rest.starts_with(' ') {
            return None;
        }
        rest = rest.trim_start_matches(' ');
    }
    let program = match words.as_slice() {
        [POSTGRES, ..] => POSTGRES,
        ["locale", "-a"] => LOCALE,
        _ => return None,
    };
    Some(Command {
        program,
        words,
        redirects,
    })
}

fn read(line: &CStr) -> Option<Command<'_>> {
    line.to_str().ok().and_then(parse)
}

/// Says on stderr that `line` did not run, and why, as one line whatever it
/// holds, since `{:?}` escapes a line break.
fn refuse(line: &CStr, error: Errno) {
    let said = if read(line).is_some() {
        format!("{REFUSED} {line:?}: {error}\n")
    } else {
        format!("{REFUSED} {line:?}: not a command initdb writes\n")
    };
    // Not eprintln, which panics when stderr is closed
    let _ = io::stderr().write_all(said.as_bytes());
}

/// Starts the program a command line names, with `pipe`'s end as the given
/// descriptor. A line that is not taken fails with ENOENT, as a missing shell.
fn spawn(line: &CStr, pipe: Option<(&OwnedFd, RawFd)>) -> nix::Result<Pid> {
    let command = read(line).ok_or(Errno::ENOENT)?;

    let mut actions = PosixSpawnFileActions::init()?;
    if let Some((end, fd)) = pipe {
        actions.add_dup2(end.as_raw_fd(), fd)?;
    }
    // In the order written, as a shell applies them
    for redirect in &command.redirects {
        match redirect {
            Redirect::StdinNull => actions.add_open(0, DEV_NULL, OFlag::O_RDONLY, Mode::empty())?,
            Redirect::StdoutNull => {
                actions.add_open(1, DEV_NULL, OFlag::O_WRONLY, Mode::empty())?;
            }
            Redirect::StderrToStdout => actions.add_dup2(1, 2)?,
        }
    }
    let c_string = |bytes: Vec<u8>| CString::new(bytes).map_err(|_| Errno::EINVAL);
    let argv = command
        .words
        .iter()
        .map(|w| c_string(w.as_bytes().to_vec()));
    let argv = argv.collect::<nix::Result<Vec<_>>>()?;
    // LD_PRELOAD goes on with the rest: the backend itself runs `locale -a`
    let environ = env::vars_os()
        .map(|(name, value)| c_string([name.into_vec(), value.into_vec()].join(&b'=')));
    let environ = environ.collect::<nix::Result<Vec<_>>>()?;
    posix_spawn(
        command.program,
        &actions,
        &PosixSpawnAttr::init()?,
        &argv,
        &environ,
    )
}

/// Waits for a program to end and returns its status as `waitpid(2)` gives it.
fn wait(pid: Pid) -> nix::Result<c_int> {
    loop {
        match waitpid(pid, None) {
            Ok(WaitStatus::Exited(_, code)) => return Ok(code << 8),
            Ok(WaitStatus::Signaled(_, signal, core)) => {
                return Ok(signal as c_int | if core { 0x80 } else { 0 });
            }
            Ok(_) | Err(Errno::EINTR) => {}
            Err(error) => return Err(error),
        }
    }
}

fn streams() -> MutexGuard<'static, Vec<(usize, Pid)>> {
    STREAMS.lock().unwrap_or_else(PoisonError::into_inner)
}

/// Sets errno and returns what the C function returns on failure.
fn fail<T>(error: Errno, value: T) -> T {
    error.set();
    value
}

fn open(line: &CStr, mode: &CStr) -> nix::Result<*mut FILE> {
    // Close-on-exec, so no later program inherits our end
    let (read, write) = pipe2(OFlag::O_CLOEXEC)?;
    let (ours, theirs, fd) = match mode.to_bytes() {
        b"r" => (read, write, 1),
        b"w" => (write, read, 0),
        _ => return Err(Errno::EINVAL),
    };
    // SAFETY: the descriptor is open, and mode is a C string that names the
    // direction it was opened for.
    let stream = unsafe { libc::fdopen(ours.as_raw_fd(), mode.as_ptr()) };
    if stream.is_null() {
        return Err(Errno::last());
    }
    // The stream owns the descriptor now
    let _ = ours.into_raw_fd();
    match spawn(line, Some((&theirs, fd))) {
        Ok(pid) => {
            streams().push((stream as usize, pid));
            Ok(stream)
        }
        Err(error) => {
            // SAFETY: fdopen made the stream above and nothing else holds it.
            unsafe { libc::fclose(stream) };
            Err(error)
        }
    }
}

/// # Safety
/// As popen(3): both arguments are C strings.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn popen(line: *const c_char, mode: *const c_char) -> *mut FILE {
    // SAFETY: the caller passes two C strings.
    let (line, mode) = unsafe { (CStr::from_ptr(line), CStr::from_ptr(mode)) };
    open(line, mode).unwrap_or_else(|error| {
        refuse(line, error);
        fail(error, ptr::null_mut())
    })
}

/// # Safety
/// As pclose(3): `popen` returned `stream`, and it is not used again.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn pclose(stream: *mut FILE) -> c_int {
    let mut open = streams();
    let Some(at) = open.iter().position(|(s, _)| *s == stream as usize) else {
        return fail(Errno::ECHILD, -1);
    };
    let (_, pid) = open.swap_remove(at);
    drop(open);
    // SAFETY: the list held the stream, so popen made it and it is still open.
    unsafe { libc::fclose(stream) };
    wait(pid).unwrap_or_else(|error| fail(error, -1))
}

/// # Safety
/// As system(3): `line` is a C string or null.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn system(line: *const c_char) -> c_int {
    if line.is_null() {
        return 0; // system(NULL) asks for a shell: there is none
    }
    // SAFETY: not null, so the caller passes a C string.
    let line = unsafe { CStr::from_ptr(line) };
    match spawn(line, None) {
        Ok(pid) => wait(pid).unwrap_or_else(|error| fail(error, -1)),
        Err(error) => {
            refuse(line, error);
            fail(error, NOT_RUN)
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    /// Runs the C functions in a process of its own, whose stderr it reads.
    /// The server is not in the image the tests run in, so it cannot start.
    #[test]
    fn says_on_one_line_what_it_did_not_run() {
        const CHILD: &str = "DIVBAST_INITDB_TEST_CHILD";
        let not_started = CString::new(format!("\"{POSTGRES}\" --check")).unwrap();
        if env::var_os(CHILD).is_some() {
            // SAFETY: every argument is a C string.
            unsafe {
                assert_eq!(system(c"id\nid \xff".as_ptr()), NOT_RUN);
                assert_eq!(system(not_started.as_ptr()), NOT_RUN);
                assert!(popen(not_started.as_ptr(), c"r".as_ptr()).is_null());
            }
            return;
        }
        let child = std::process::Command::new(env::current_exe().unwrap())
            .args([
                "--exact",
                "tests::says_on_one_line_what_it_did_not_run",
                "--nocapture",
            ])
            .env(CHILD, "1")
            .output()
            .unwrap();
        assert!(child.status.success(), "{child:?}");
        let refused = format!("{REFUSED} \"id\\nid \\xff\": not a command initdb writes");
        let failed = format!("{REFUSED} {not_started:?}: ENOENT: No such file or directory");
        let stderr = String::from_utf8(child.stderr).unwrap();
        let said: Vec<_> = stderr.lines().filter(|l| l.contains("divbast")).collect();
        assert_eq!(said, [refused, failed.clone(), failed], "{stderr}");
    }

    #[test]
    fn takes_only_what_initdb_writes() {
        let check = format!("\"{POSTGRES}\" --check -c a=1 < \"/dev/null\" > \"/dev/null\" 2>&1");
        let got = parse(&check).unwrap();
        assert_eq!(got.program, POSTGRES);
        assert_eq!(got.words, [POSTGRES, "--check", "-c", "a=1"]);
        assert_eq!(
            got.redirects,
            [
                Redirect::StdinNull,
                Redirect::StdoutNull,
                Redirect::StderrToStdout
            ]
        );
        assert_eq!(parse("locale -a").unwrap().program, LOCALE);

        for line in [
            "",
            "id",
            "locale",
            "locale -a -v",
            "/usr/bin/locale -a",
            "postgres -V",
            "\"/tmp/postgres\" -V",
        ] {
            assert_eq!(parse(line), None, "{line}");
        }
        for tail in [
            "; id",
            "| id",
            "&& id",
            "& id",
            "\nid",
            "$HOME",
            "\"$HOME\"",
            "`id`",
            "'a b'",
            "\"a",
            "\"a\"b",
            "\\a",
            "*",
            "~",
            "#",
            "> /tmp/x",
            ">> /dev/null",
            "2> /dev/null",
            "2>&1x",
        ] {
            let line = format!("\"{POSTGRES}\" -V {tail}");
            assert_eq!(parse(&line), None, "{line}");
        }
    }
}
