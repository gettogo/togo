//! Keep only successful opens. Waiting for the launcher is different from a
//! locked or damaged database. No socket or cache exists on a waiting stream.
use crate::{
    cache::Fault,
    window::{Signal, Stream},
    Workspace,
};
use serde_json::{json, Value};
use std::{
    collections::HashMap,
    path::Path,
    sync::{mpsc::Receiver, Mutex},
};

#[derive(Default)]
pub(super) struct Host {
    ready: Mutex<Option<Workspace>>,
    waiting: Mutex<HashMap<String, Stream>>,
}

impl Host {
    pub fn current(&self) -> Option<Workspace> {
        self.ready.lock().ok()?.clone()
    }

    pub fn open(&self, home: &Path, installation: &str) -> Result<Option<Workspace>, Fault> {
        if !home.is_absolute() || installation.is_empty() {
            return Err(Fault::Storage);
        }
        let mut ready = self.ready.lock().map_err(|_| Fault::Storage)?;
        if ready.is_none() {
            if !home.try_exists()? {
                return Ok(None);
            }
            *ready = Some(Workspace::start(home, installation)?);
        }
        Ok(ready.clone())
    }

    pub fn wait(&self, label: &str) -> (String, Receiver<Signal>) {
        let (mut stream, rx) = Stream::new();
        let id = stream.id.clone();
        stream.connection(json!({"phase":"connecting","machine":"","verifiedAt":null}));
        self.waiting
            .lock()
            .unwrap()
            .insert(label.to_owned(), stream);
        (id, rx)
    }

    pub fn cancel_wait(&self, label: &str) {
        self.waiting.lock().unwrap().remove(label);
    }

    pub fn next(&self, label: &str, id: &str, available: bool) -> Option<Value> {
        let mut map = self.waiting.lock().ok()?;
        let stream = map.get_mut(label).filter(|s| s.id == id)?;
        if available && stream.active() {
            stream.invalidate("refresh");
        }
        stream.next()
    }

    pub fn ack(&self, label: &str, id: &str, seq: u64) -> bool {
        let mut map = self.waiting.lock().unwrap();
        let Some(stream) = map.get_mut(label).filter(|s| s.id == id) else {
            return false;
        };
        if !stream.ack(seq) {
            return false;
        }
        // A waiting stream has exactly two events. The folder can appear
        // before the first ack, when reset is pending but still unsent.
        if seq == 2 {
            map.remove(label);
        }
        true
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::{cache::Cache, wire::tests::Home};
    use std::os::unix::fs::DirBuilderExt;

    #[test]
    fn late_home_reports_connecting_and_a_retry_opens_it() {
        let host = Host::default();
        let root = Home::new();
        let late = root.0.join("later");
        assert!(host.open(&late, "test").unwrap().is_none());
        let (id, _rx) = host.wait("window");
        let event = host.next("window", &id, false).unwrap();
        assert_eq!(event["state"]["phase"], "connecting");
        std::fs::DirBuilder::new()
            .mode(0o700)
            .create(&late)
            .unwrap();
        assert!(host.next("window", &id, true).is_none());
        assert!(!host.ack("other", &id, 1));
        assert!(host.ack("window", &id, 1));
        assert_eq!(host.next("window", &id, true).unwrap()["type"], "reset");
        assert!(host.ack("window", &id, 2));
        assert!(host.open(&late, "test").unwrap().is_some());
    }

    #[test]
    fn a_closed_window_cannot_wake_when_the_home_appears() {
        let host = Host::default();
        let (id, rx) = host.wait("page");
        assert!(matches!(rx.recv(), Ok(Signal::Ready)));
        host.cancel_wait("page");
        assert!(rx.recv().is_err());
        assert!(host.next("page", &id, true).is_none());
        assert!(!host.ack("page", &id, 1));
    }

    #[test]
    fn the_previous_instance_can_release_the_copy_for_a_later_subscribe() {
        let host = Host::default();
        let home = Home::new();
        let writer = Cache::open(&home.0, "test").unwrap();
        assert!(matches!(host.open(&home.0, "test"), Err(Fault::Busy)));
        assert!(host.current().is_none());
        drop(writer);
        assert!(matches!(host.open(&home.0, "wrong"), Err(Fault::Storage)));
        assert!(host.current().is_none());
        assert!(host.open(&home.0, "test").unwrap().is_some());
        assert!(host.current().is_some());
    }
}

#[cfg(test)]
mod paths {
    use super::*;
    use crate::wire::tests::Home;
    use std::os::unix::fs::{symlink, PermissionsExt};

    #[test]
    fn alias_start_uses_the_private_target_for_cache_and_socket() {
        let home = Home::new();
        let alias_root = Home::new();
        let alias = alias_root.0.join("link");
        symlink(&home.0, &alias).unwrap();
        let listener = home.listen();
        listener.set_nonblocking(true).unwrap();
        let work = Workspace::start(&alias, "installation").unwrap();
        let until = std::time::Instant::now() + std::time::Duration::from_secs(4);
        while let Err(e) = listener.accept() {
            assert!(
                e.kind() == std::io::ErrorKind::WouldBlock && std::time::Instant::now() < until
            );
            std::thread::sleep(std::time::Duration::from_millis(5));
        }
        assert!(home.0.join("preview-cache/copy.sqlite").exists());
        drop(work);
    }

    #[cfg(target_os = "macos")]
    #[test]
    fn alias_start_mac_tmp_resolves_before_sqlite_open() {
        let home = Home::new();
        let alias = Path::new("/tmp").join(home.0.file_name().unwrap());
        assert!(Workspace::start(&alias, "installation").is_ok());
    }

    #[test]
    fn alias_start_applies_the_socket_limit_to_the_target() {
        use std::os::unix::fs::DirBuilderExt;
        let home = Home::new();
        let alias = home.0.join("link");
        let target = home.0.join("a".repeat(103));
        std::fs::DirBuilder::new()
            .mode(0o700)
            .create(&target)
            .unwrap();
        symlink(&target, &alias).unwrap();
        assert!(matches!(
            Workspace::start(&alias, "installation"),
            Err(Fault::Limit)
        ));
        assert!(!target.join("preview-cache").exists());
    }

    #[test]
    fn alias_start_rejects_a_public_target() {
        let home = Home::new();
        let alias_root = Home::new();
        let alias = alias_root.0.join("link");
        symlink(&home.0, &alias).unwrap();
        std::fs::set_permissions(&home.0, std::fs::Permissions::from_mode(0o755)).unwrap();
        assert!(matches!(
            Workspace::start(&alias, "installation"),
            Err(Fault::Storage)
        ));
        assert!(!home.0.join("preview-cache").exists());
    }
}
