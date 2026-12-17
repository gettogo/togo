//! The launch context: which private helper home this preview reads, and
//! this installation's ID. The workspace library reads both from the
//! environment, so they are checked here and set before anything starts.
//! An unchecked value from outside never reaches the library.

use std::{
    env,
    ffi::OsString,
    fs,
    io::{self, Read, Write},
    os::unix::{
        ffi::OsStrExt,
        fs::{MetadataExt, OpenOptionsExt},
    },
    path::{Component, Path, PathBuf},
};

pub const HOME_VAR: &str = "TOGO_PREVIEW_HOME";
pub const ID_VAR: &str = "TOGO_PREVIEW_ID";
pub const IDENTIFIER: &str = "dev.togoapp.preview";
// `open` does not pass the caller's environment, so the launcher can give
// the home as one argument instead: --preview-home=/path or two words.
const HOME_ARG: &str = "--preview-home";
// macOS gives sun_path 104 bytes, one of them the closing NUL.
const SOCKET_MAX: usize = 103;
const SOCKET: &str = "run/togo.sock";
const ID_FILE: &str = "installation-id";

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Problem {
    Missing,
    NotAbsolute,
    TooLong,
    NotFolder,
    MainHome,
    NotPrivate,
    NoId,
}

impl Problem {
    pub fn message(self) -> &'static str {
        match self {
            Problem::Missing => {
                "Togo Preview opens from its launcher, which gives it a private helper folder. Start it from the launcher."
            }
            Problem::NotAbsolute => "The preview folder must be a full path that starts with a slash.",
            Problem::TooLong => {
                "The preview folder path is too long for the Mac socket. Choose a shorter folder."
            }
            Problem::NotFolder => "The preview folder path points at something that is not a folder.",
            Problem::MainHome => {
                "The preview reads only its own helper folder, never the main Togo folder."
            }
            Problem::NotPrivate => "The preview folder must belong to you and be writable only by you.",
            Problem::NoId => "Togo Preview could not keep its installation ID in its data folder.",
        }
    }
}

/// The result of reading the launch context, kept as app state so the
/// window can say why it cannot connect.
pub struct Launch(pub Option<Problem>);

/// Reads, checks and publishes the launch context. Call it first in main,
/// while the process still has one thread, because it sets the environment.
pub fn prepare() -> Launch {
    let checked = home_from(env::args_os().skip(1), env::var_os(HOME_VAR))
        .and_then(|home| check(&home, env::var_os("HOME").as_deref().map(Path::new)))
        .and_then(|home| {
            let id = data_dir()
                .ok_or(Problem::NoId)
                .and_then(|dir| installation_id(&dir).map_err(|_| Problem::NoId))?;
            Ok((home, id))
        });
    match checked {
        Ok((home, id)) => {
            env::set_var(HOME_VAR, home);
            env::set_var(ID_VAR, id);
            Launch(None)
        }
        Err(problem) => {
            env::remove_var(HOME_VAR);
            env::remove_var(ID_VAR);
            eprintln!("togo-preview: {}", problem.message());
            Launch(Some(problem))
        }
    }
}

/// The argument wins over the environment. Other arguments are ignored,
/// since the system can add its own.
pub fn home_from(
    mut args: impl Iterator<Item = OsString>,
    var: Option<OsString>,
) -> Result<PathBuf, Problem> {
    let prefix = format!("{HOME_ARG}=");
    let mut found = None;
    while let Some(arg) = args.next() {
        let bytes = arg.as_bytes();
        if bytes == HOME_ARG.as_bytes() {
            found = args.next();
        } else if let Some(rest) = bytes.strip_prefix(prefix.as_bytes()) {
            found = Some(OsString::from(std::ffi::OsStr::from_bytes(rest)));
        }
    }
    match found.or(var) {
        Some(home) if !home.is_empty() => Ok(PathBuf::from(home)),
        _ => Err(Problem::Missing),
    }
}

/// Returns the home as given; the library resolves links itself. The
/// socket length is counted on the resolved path, as the library counts
/// it, so a link to a long folder gets the plain message here. A folder
/// that is not there yet is accepted: the library waits for it.
pub fn check(home: &Path, user_home: Option<&Path>) -> Result<PathBuf, Problem> {
    if !home.is_absolute()
        || home
            .components()
            .any(|c| matches!(c, Component::ParentDir | Component::CurDir))
    {
        return Err(Problem::NotAbsolute);
    }
    if home.file_name().is_some_and(|name| name == ".togo") {
        return Err(Problem::MainHome);
    }
    let path = match fs::metadata(home) {
        Ok(meta) => existing(home, &meta, user_home)?,
        Err(err) if err.kind() == io::ErrorKind::NotFound => resolve_parent(home),
        Err(_) => return Err(Problem::NotFolder),
    };
    if path.join(SOCKET).as_os_str().as_bytes().len() > SOCKET_MAX {
        return Err(Problem::TooLong);
    }
    Ok(home.to_owned())
}

fn existing(
    home: &Path,
    meta: &fs::Metadata,
    user_home: Option<&Path>,
) -> Result<PathBuf, Problem> {
    if !meta.is_dir() {
        return Err(Problem::NotFolder);
    }
    let resolved = home.canonicalize().map_err(|_| Problem::NotFolder)?;
    if let Some(user) = user_home {
        let main = [user.to_owned(), user.join(".togo")];
        if main
            .iter()
            .any(|p| p.canonicalize().is_ok_and(|p| p == resolved))
            || resolved.ends_with(".togo")
        {
            return Err(Problem::MainHome);
        }
    }
    // SAFETY: geteuid has no preconditions and cannot fail.
    let me = unsafe { libc::geteuid() };
    if meta.uid() != me || meta.mode() & 0o022 != 0 {
        return Err(Problem::NotPrivate);
    }
    Ok(resolved)
}

// For a home still to be made, resolve the folder it will be made in.
fn resolve_parent(home: &Path) -> PathBuf {
    match (home.parent().map(Path::canonicalize), home.file_name()) {
        (Some(Ok(parent)), Some(name)) => parent.join(name),
        _ => home.to_owned(),
    }
}

/// The app's own data folder, for the installation ID and window frame.
pub fn data_dir() -> Option<PathBuf> {
    let home = PathBuf::from(env::var_os("HOME")?);
    if cfg!(target_os = "macos") {
        return Some(home.join("Library/Application Support").join(IDENTIFIER));
    }
    let base = env::var_os("XDG_DATA_HOME")
        .map(PathBuf::from)
        .filter(|p| p.is_absolute())
        .unwrap_or_else(|| home.join(".local/share"));
    Some(base.join(IDENTIFIER))
}

fn valid_id(id: &str) -> bool {
    (1..=256).contains(&id.len()) && id.bytes().all(|b| b.is_ascii_alphanumeric() || b == b'-')
}

/// Made once and kept, so the cache under the home stays this
/// installation's across restarts.
pub fn installation_id(dir: &Path) -> io::Result<String> {
    let path = dir.join(ID_FILE);
    if let Ok(saved) = fs::read_to_string(&path) {
        let saved = saved.trim();
        if valid_id(saved) {
            return Ok(saved.to_owned());
        }
    }
    fs::create_dir_all(dir)?;
    let mut bytes = [0u8; 16];
    fs::File::open("/dev/urandom")?.read_exact(&mut bytes)?;
    let id: String = bytes.iter().map(|b| format!("{b:02x}")).collect();
    let temp = dir.join(format!("{ID_FILE}.new"));
    let mut file = fs::OpenOptions::new()
        .write(true)
        .create(true)
        .truncate(true)
        .mode(0o600)
        .open(&temp)?;
    file.write_all(id.as_bytes())?;
    file.sync_all()?;
    fs::rename(&temp, &path)?;
    Ok(id)
}

#[cfg(test)]
#[path = "launch_tests.rs"]
mod tests;
