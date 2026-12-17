use super::*;
use std::os::unix::fs::PermissionsExt;

fn scratch(name: &str) -> PathBuf {
    // Short, so the resolved path stays under the socket limit; /tmp is
    // itself a link on macOS.
    let dir = Path::new("/tmp").join(format!("tpt-{}-{name}", std::process::id()));
    let _ = fs::remove_dir_all(&dir);
    fs::create_dir_all(&dir).unwrap();
    fs::set_permissions(&dir, fs::Permissions::from_mode(0o700)).unwrap();
    dir
}

// "/run/togo.sock" adds 14 bytes, so an 89 byte home makes 103.
fn home_of(bytes: usize, fill: &str) -> PathBuf {
    let mut s = String::from("/");
    while s.len() + fill.len() <= bytes {
        s.push_str(fill);
    }
    while s.len() < bytes {
        s.push('a');
    }
    assert_eq!(s.len(), bytes);
    PathBuf::from(s)
}

#[test]
fn socket_path_limit_counts_bytes() {
    assert!(check(&home_of(89, "a"), None).is_ok());
    assert_eq!(check(&home_of(90, "a"), None), Err(Problem::TooLong));
    // A two byte letter counts twice.
    assert!(check(&home_of(89, "é"), None).is_ok());
    assert_eq!(check(&home_of(90, "é"), None), Err(Problem::TooLong));
}

#[test]
fn missing_or_relative_home_is_refused() {
    let none = std::iter::empty::<OsString>();
    assert_eq!(home_from(none, None), Err(Problem::Missing));
    assert_eq!(
        home_from(std::iter::empty(), Some("".into())),
        Err(Problem::Missing)
    );
    assert_eq!(
        check(Path::new("relative/home"), None),
        Err(Problem::NotAbsolute)
    );
    assert_eq!(
        check(Path::new("/tmp/a/../b"), None),
        Err(Problem::NotAbsolute)
    );
}

#[test]
fn argument_wins_over_environment() {
    let args = ["-psn_0_1", "--preview-home", "/x/one"].map(OsString::from);
    let home = home_from(args.into_iter(), Some("/x/env".into())).unwrap();
    assert_eq!(home, Path::new("/x/one"));
    let args = ["--preview-home=/x/two"].map(OsString::from);
    assert_eq!(
        home_from(args.into_iter(), None).unwrap(),
        Path::new("/x/two")
    );
    let env = home_from(std::iter::empty(), Some("/x/env".into())).unwrap();
    assert_eq!(env, Path::new("/x/env"));
}

#[test]
fn main_home_is_refused() {
    let user = scratch("user");
    fs::create_dir(user.join(".togo")).unwrap();
    fs::set_permissions(user.join(".togo"), fs::Permissions::from_mode(0o700)).unwrap();
    assert_eq!(
        check(&user.join(".togo"), Some(&user)),
        Err(Problem::MainHome)
    );
    assert_eq!(check(&user, Some(&user)), Err(Problem::MainHome));
    let link = user.join("other");
    std::os::unix::fs::symlink(user.join(".togo"), &link).unwrap();
    assert_eq!(check(&link, Some(&user)), Err(Problem::MainHome));
    fs::remove_dir_all(user).unwrap();
}

#[test]
fn folder_must_be_private_and_a_folder() {
    let dir = scratch("private");
    let home = dir.join("home");
    // Not there yet: the library waits for it.
    assert_eq!(check(&home, None), Ok(home.clone()));
    fs::write(&home, b"").unwrap();
    assert_eq!(check(&home, None), Err(Problem::NotFolder));
    fs::remove_file(&home).unwrap();
    fs::create_dir(&home).unwrap();
    fs::set_permissions(&home, fs::Permissions::from_mode(0o777)).unwrap();
    assert_eq!(check(&home, None), Err(Problem::NotPrivate));
    fs::set_permissions(&home, fs::Permissions::from_mode(0o700)).unwrap();
    assert_eq!(check(&home, None), Ok(home.clone()));
    fs::remove_dir_all(dir).unwrap();
}

#[test]
fn installation_id_is_made_once() {
    let dir = scratch("id").join("data");
    let first = installation_id(&dir).unwrap();
    assert!(valid_id(&first));
    assert_eq!(installation_id(&dir).unwrap(), first);
    let mode = fs::metadata(dir.join(ID_FILE))
        .unwrap()
        .permissions()
        .mode();
    assert_eq!(mode & 0o777, 0o600);
    fs::write(dir.join(ID_FILE), "bad id\n").unwrap();
    assert_ne!(installation_id(&dir).unwrap(), first);
    fs::remove_dir_all(dir.parent().unwrap()).unwrap();
}

#[test]
fn a_link_is_kept_and_its_target_counted() {
    let dir = scratch("links");
    let real = dir.join("real");
    fs::create_dir(&real).unwrap();
    fs::set_permissions(&real, fs::Permissions::from_mode(0o700)).unwrap();
    let link = dir.join("link");
    std::os::unix::fs::symlink(&real, &link).unwrap();
    assert_eq!(check(&link, None), Ok(link.clone()));
    // A short link to a folder whose socket path is too long.
    let long = dir.join("a".repeat(90));
    fs::create_dir(&long).unwrap();
    fs::set_permissions(&long, fs::Permissions::from_mode(0o700)).unwrap();
    let short = dir.join("s");
    std::os::unix::fs::symlink(&long, &short).unwrap();
    assert_eq!(check(&short, None), Err(Problem::TooLong));
    fs::remove_dir_all(dir).unwrap();
}
