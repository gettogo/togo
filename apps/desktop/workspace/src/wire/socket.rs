use super::{Error, TIMEOUT};
use std::fs;
use std::io::{self, Read, Write};
use std::mem;
use std::net::Shutdown;
use std::os::fd::{AsRawFd, FromRawFd};
use std::os::unix::ffi::OsStrExt;
use std::os::unix::fs::{FileTypeExt, MetadataExt};
use std::os::unix::net::UnixStream;
use std::path::{Component, Path, PathBuf};
use std::time::Instant;

// Leave one byte for a NUL in Darwin's sockaddr_un, even on a Linux test host.
pub(super) fn path(home: &Path) -> Result<PathBuf, Error> {
    if !home.is_absolute() || home.components().any(|p| p == Component::ParentDir) {
        return Err(Error::Invalid);
    }
    let path = home.join("run/togo.sock");
    let bytes = path.as_os_str().as_bytes();
    if bytes.len() > 103 {
        return Err(Error::Limit);
    }
    if bytes.contains(&0) {
        return Err(Error::Invalid);
    }
    Ok(path)
}

// Recheck all three identities after connect, before sending even hello.
fn identities(home: &Path, endpoint: &Path, uid: u32) -> Result<[(u64, u64); 3], Error> {
    let private = |path: &Path, socket: bool| {
        let meta = fs::symlink_metadata(path).map_err(|_| Error::Offline)?;
        let kind = meta.file_type();
        let valid = if socket {
            kind.is_socket() && meta.mode() & 0o777 == 0o600
        } else {
            kind.is_dir() && meta.mode() & 0o077 == 0
        };
        if !valid || meta.uid() != uid {
            return Err(Error::Invalid);
        }
        Ok((meta.dev(), meta.ino()))
    };
    Ok([
        private(home, false)?,
        private(&home.join("run"), false)?,
        private(endpoint, true)?,
    ])
}

#[cfg(target_os = "macos")]
fn peer_uid(socket: &UnixStream) -> Result<u32, Error> {
    let (mut uid, mut gid) = (0, 0);
    // SAFETY: the socket stays open for the call and both outputs are writable.
    if unsafe { libc::getpeereid(socket.as_raw_fd(), &mut uid, &mut gid) } == 0 {
        Ok(uid)
    } else {
        Err(Error::Invalid)
    }
}

#[cfg(target_os = "linux")]
fn peer_uid(socket: &UnixStream) -> Result<u32, Error> {
    let mut cred = mem::MaybeUninit::<libc::ucred>::uninit();
    let size = mem::size_of::<libc::ucred>() as libc::socklen_t;
    let mut len = size;
    // SAFETY: the output has exactly len bytes. Read only after a full result.
    unsafe {
        if libc::getsockopt(
            socket.as_raw_fd(),
            libc::SOL_SOCKET,
            libc::SO_PEERCRED,
            cred.as_mut_ptr().cast(),
            &mut len,
        ) == 0
            && len == size
        {
            Ok(cred.assume_init().uid)
        } else {
            Err(Error::Invalid)
        }
    }
}

fn wait(socket: &UnixStream, events: libc::c_short, until: Instant) -> Result<bool, Error> {
    let mut p = libc::pollfd {
        fd: socket.as_raw_fd(),
        events,
        revents: 0,
    };
    loop {
        let left = until.saturating_duration_since(Instant::now());
        if left.is_zero() {
            return Ok(false);
        }
        let ms = left.as_millis().saturating_add(1).min(i32::MAX as u128) as i32;
        // SAFETY: one initialized pollfd, borrowed for the call.
        let n = unsafe { libc::poll(&mut p, 1, ms) };
        if n > 0 {
            // On HUP, read any last bytes before observing EOF.
            return Ok(true);
        }
        if n < 0 && io::Error::last_os_error().kind() != io::ErrorKind::Interrupted {
            return Err(Error::Offline);
        }
    }
}

// UnixStream::connect can wait for a full accept queue. Set nonblocking before connecting.
fn dial(endpoint: &Path) -> Result<UnixStream, Error> {
    let until = Instant::now() + TIMEOUT;
    // SAFETY: socket returns a new descriptor and ownership transfers to UnixStream exactly once.
    let socket = unsafe {
        let fd = libc::socket(libc::AF_UNIX, libc::SOCK_STREAM, 0);
        if fd < 0 {
            return Err(Error::Offline);
        }
        let socket = UnixStream::from_raw_fd(fd);
        if libc::fcntl(fd, libc::F_SETFD, libc::FD_CLOEXEC) != 0 {
            return Err(Error::Offline);
        }
        socket
    };
    socket.set_nonblocking(true).map_err(|_| Error::Offline)?;
    // SAFETY: sockaddr_un contains only integers and a fixed byte array.
    let mut addr: libc::sockaddr_un = unsafe { mem::zeroed() };
    addr.sun_family = libc::AF_UNIX as libc::sa_family_t;
    let bytes = endpoint.as_os_str().as_bytes();
    if bytes.len() >= addr.sun_path.len() {
        return Err(Error::Limit);
    }
    for (dst, src) in addr.sun_path.iter_mut().zip(bytes) {
        *dst = *src as libc::c_char;
    }
    let len = mem::size_of_val(&addr) as libc::socklen_t;
    #[cfg(target_os = "macos")]
    {
        addr.sun_len = len as u8;
    }
    // SAFETY: addr is a fully initialized, NUL-terminated AF_UNIX address of the stated size.
    let rc = unsafe {
        libc::connect(
            socket.as_raw_fd(),
            (&addr as *const libc::sockaddr_un).cast(),
            len,
        )
    };
    if rc != 0 {
        if io::Error::last_os_error().raw_os_error() != Some(libc::EINPROGRESS)
            || !wait(&socket, libc::POLLOUT, until)?
            || socket.take_error().map_err(|_| Error::Offline)?.is_some()
        {
            return Err(Error::Offline);
        }
    }
    Ok(socket)
}

pub(super) struct Frames {
    socket: UnixStream,
    header: [u8; 4],
    payload: Vec<u8>,
    received: usize,
    // Fixed at the first byte, not restarted by a short poll or a slow peer.
    expires: Option<Instant>,
}

impl Frames {
    pub(super) fn connect(home: &Path) -> Result<Self, Error> {
        // Normalize trailing separators before checking the final path component.
        let home = home.components().collect::<PathBuf>();
        let home = home.as_path();
        let endpoint = path(home)?;
        // SAFETY: geteuid has no arguments or failure mode.
        let uid = unsafe { libc::geteuid() };
        let before = identities(home, &endpoint, uid)?;
        let socket = dial(&endpoint)?;
        if peer_uid(&socket)? != uid || before != identities(home, &endpoint, uid)? {
            return Err(Error::Invalid);
        }
        Ok(Self {
            socket,
            header: [0; 4],
            payload: Vec::new(),
            received: 0,
            expires: None,
        })
    }

    pub(super) fn close(&self) {
        let _ = self.socket.shutdown(Shutdown::Both);
    }

    pub(super) fn send(&mut self, bytes: &[u8], until: Instant) -> Result<(), Error> {
        let header = (bytes.len() as u32).to_be_bytes();
        for mut rest in [&header[..], bytes] {
            while !rest.is_empty() {
                if Instant::now() >= until {
                    return Err(Error::Offline);
                }
                match self.socket.write(rest) {
                    Ok(0) => return Err(Error::Offline),
                    Ok(n) => rest = &rest[n..],
                    Err(e) if e.kind() == io::ErrorKind::Interrupted => continue,
                    Err(e) if e.kind() == io::ErrorKind::WouldBlock => {
                        if !wait(&self.socket, libc::POLLOUT, until)? {
                            return Err(Error::Offline);
                        }
                    }
                    Err(_) => return Err(Error::Offline),
                }
            }
        }
        Ok(())
    }

    // A zero wait drains an already available frame. A partial one stays in this
    // connection across calls, never in the next connection to the same helper.
    pub(super) fn receive(
        &mut self,
        until: Instant,
        limit: usize,
    ) -> Result<Option<Vec<u8>>, Error> {
        let mut reads = 0;
        loop {
            let now = Instant::now();
            if self.expires.is_some_and(|at| now >= at) {
                return Err(Error::Offline);
            }
            if reads >= 2 && now >= until {
                return Ok(None);
            }
            reads += 1;
            let part = if self.received < 4 {
                &mut self.header[self.received..]
            } else {
                &mut self.payload[self.received - 4..]
            };
            match self.socket.read(part) {
                Ok(0) => return Err(Error::Offline),
                Ok(n) => {
                    self.expires.get_or_insert(now + TIMEOUT);
                    self.received += n;
                    if self.received == 4 {
                        let size = u32::from_be_bytes(self.header) as usize;
                        if size == 0 {
                            return Err(Error::Invalid);
                        }
                        if size > limit {
                            return Err(Error::Limit);
                        }
                        self.payload.resize(size, 0);
                    } else if self.received == self.payload.len() + 4 {
                        self.received = 0;
                        self.expires = None;
                        return Ok(Some(mem::take(&mut self.payload)));
                    }
                }
                Err(e) if e.kind() == io::ErrorKind::Interrupted => continue,
                Err(e) if e.kind() == io::ErrorKind::WouldBlock => {
                    let deadline = self.expires.map_or(until, |expiry| expiry.min(until));
                    if !wait(&self.socket, libc::POLLIN, deadline)? {
                        if self.expires.is_some_and(|at| Instant::now() >= at) {
                            return Err(Error::Offline);
                        }
                        return Ok(None);
                    }
                }
                Err(_) => return Err(Error::Offline),
            }
        }
    }
}
