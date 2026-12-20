use crate::policy;
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::{
    fs, io,
    path::{Path, PathBuf},
    time::{SystemTime, UNIX_EPOCH},
};

#[derive(Debug, Serialize, Deserialize)]
pub struct Server {
    pub origin: String,
    pub name: String,
    last_used: u64,
    #[serde(default)]
    pub notifications: bool,
}

fn timestamp() -> u64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .unwrap_or_default()
        .as_secs()
}

pub fn profile_id(origin: &str) -> [u8; 32] {
    Sha256::digest(origin.as_bytes()).into()
}

pub fn profile(dir: &Path, origin: &str) -> PathBuf {
    let hash: String = profile_id(origin)
        .iter()
        .map(|byte| format!("{byte:02x}"))
        .collect();
    dir.join("profiles").join(hash)
}

pub struct Servers {
    dir: PathBuf,
    pub entries: Vec<Server>,
}

impl Servers {
    pub fn open(dir: PathBuf) -> io::Result<Self> {
        let mut servers = Self {
            dir,
            entries: Vec::new(),
        };
        let file = servers.dir.join("servers.json");
        match fs::read(&file) {
            Ok(data) => match serde_json::from_slice::<Vec<Server>>(&data) {
                Ok(entries) => {
                    for entry in entries {
                        if policy::server(&entry.origin)
                            .is_some_and(|url| url.origin().ascii_serialization() == entry.origin)
                            && !servers.contains(&entry.origin)
                        {
                            servers.entries.push(entry);
                        }
                    }
                }
                Err(_) => fs::rename(file, servers.dir.join("servers.corrupt"))?,
            },
            Err(e) if e.kind() == io::ErrorKind::NotFound => {
                let legacy = servers.dir.join("server");
                if legacy.try_exists()? {
                    let data = fs::read(&legacy)?;
                    if let Some(address) = std::str::from_utf8(&data)
                        .ok()
                        .filter(|s| policy::server(s).is_some())
                    {
                        servers.remember(address, false)?;
                        fs::remove_file(legacy)?;
                    }
                }
            }
            Err(e) => return Err(e),
        }
        Ok(servers)
    }

    pub fn contains(&self, origin: &str) -> bool {
        self.entries.iter().any(|s| s.origin == origin)
    }

    pub fn remember(&mut self, address: &str, notifications: bool) -> io::Result<()> {
        let url = policy::server(address).ok_or(io::ErrorKind::InvalidInput)?;
        let origin = url.origin().ascii_serialization();
        let mut entry = match self.entries.iter().position(|s| s.origin == origin) {
            Some(index) => self.entries.remove(index),
            None => Server {
                origin,
                name: url.host_str().unwrap().into(),
                last_used: 0,
                notifications,
            },
        };
        entry.last_used = timestamp();
        self.entries.insert(0, entry);
        self.save()
    }

    pub fn set_notifications(&mut self, origin: &str, enabled: bool) -> io::Result<()> {
        let entry = self
            .entries
            .iter_mut()
            .find(|s| s.origin == origin)
            .ok_or(io::ErrorKind::NotFound)?;
        entry.notifications = enabled;
        self.save()
    }

    pub fn remove(&mut self, origin: &str) -> io::Result<()> {
        if !self.contains(origin) {
            return Ok(());
        }
        let path = profile(&self.dir, origin);
        if path.try_exists()? {
            fs::remove_dir_all(path)?;
        }
        self.entries.retain(|s| s.origin != origin);
        self.save()
    }

    fn save(&self) -> io::Result<()> {
        fs::create_dir_all(&self.dir)?;
        let temp = self.dir.join("servers.tmp");
        fs::write(&temp, serde_json::to_vec(&self.entries)?)?;
        fs::rename(temp, self.dir.join("servers.json"))
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn fixture() -> PathBuf {
        let dir = std::env::temp_dir().join(format!(
            "factory-{}-{}",
            std::process::id(),
            std::thread::current().name().unwrap()
        ));
        fs::create_dir(&dir).unwrap();
        dir
    }

    #[test]
    fn remembers_normalized_origins_most_recent_first() {
        let dir = fixture();
        let mut servers = Servers::open(dir.clone()).unwrap();
        for address in ["host", "host:8443", "https://HOST:443/ui/"] {
            servers.remember(address, false).unwrap();
        }
        let entries = Servers::open(dir.clone()).unwrap().entries;
        assert_eq!(entries.len(), 2);
        assert_eq!(entries[0].origin, "https://host");
        assert_eq!(entries[0].name, "host");
        assert!(entries[0].last_used > 0);
        assert_eq!(entries[1].origin, "https://host:8443");
        fs::remove_dir_all(dir).unwrap();
    }

    #[test]
    fn confirmation_sets_notifications_only_for_new_servers() {
        let dir = fixture();
        let mut servers = Servers::open(dir.clone()).unwrap();
        servers.remember("one", true).unwrap();
        servers.remember("two", false).unwrap();
        servers.remember("one", false).unwrap();
        servers.remember("two", true).unwrap();
        let saved = Servers::open(dir.clone()).unwrap();
        assert!(!saved.entries[0].notifications);
        assert!(saved.entries[1].notifications);
        fs::remove_dir_all(dir).unwrap();
    }

    #[test]
    fn legacy_servers_stay_off_until_toggled() {
        let dir = fixture();
        let origin = "https://host";
        fs::write(
            dir.join("servers.json"),
            r#"[{"origin":"https://host","name":"host","last_used":1}]"#,
        )
        .unwrap();
        let mut servers = Servers::open(dir.clone()).unwrap();
        assert!(!servers.entries[0].notifications);
        servers.set_notifications(origin, true).unwrap();
        servers.remember("host:8443", false).unwrap();
        servers.remember(origin, false).unwrap();
        let mut saved = Servers::open(dir.clone()).unwrap();
        assert!(saved.entries[0].notifications);
        assert!(!saved.entries[1].notifications);
        saved.set_notifications(origin, false).unwrap();
        assert!(!Servers::open(dir.clone()).unwrap().entries[0].notifications);
        fs::remove_dir_all(dir).unwrap();
    }

    #[test]
    fn profile_paths_and_store_ids_include_scheme_host_and_port() {
        let dir = Path::new("config");
        let origin = "https://localhost";
        for other in [
            "http://localhost",
            "https://localhost:8443",
            "https://other",
        ] {
            assert_ne!(profile(dir, origin), profile(dir, other));
            assert_ne!(profile_id(origin)[..16], profile_id(other)[..16]);
        }
    }

    #[test]
    fn removing_one_profile_leaves_other_origins_intact() {
        let dir = fixture();
        let mut servers = Servers::open(dir.clone()).unwrap();
        let origins = [
            "http://localhost",
            "https://localhost",
            "https://localhost:8443",
            "https://other",
        ];
        for origin in origins {
            servers.remember(origin, false).unwrap();
            let path = profile(&dir, origin);
            assert_eq!(path.parent().unwrap(), dir.join("profiles"));
            fs::create_dir_all(&path).unwrap();
            fs::write(path.join("fixture"), origin).unwrap();
        }
        servers.remove(origins[1]).unwrap();
        let saved = Servers::open(dir.clone()).unwrap();
        assert!(!saved.contains(origins[1]));
        assert!(!profile(&dir, origins[1]).exists());
        for origin in [origins[0], origins[2], origins[3]] {
            assert_eq!(
                fs::read_to_string(profile(&dir, origin).join("fixture")).unwrap(),
                origin
            );
        }
        fs::remove_dir_all(dir).unwrap();
    }

    #[test]
    fn migrates_once_even_if_last_server_is_removed() {
        let dir = fixture();
        fs::write(dir.join("server"), "https://HOST:443").unwrap();
        let mut servers = Servers::open(dir.clone()).unwrap();
        assert!(servers.contains("https://host"));
        assert!(!dir.join("server").exists());
        servers.remove("https://host").unwrap();
        assert!(Servers::open(dir.clone()).unwrap().entries.is_empty());
        fs::remove_dir_all(dir).unwrap();
    }

    #[test]
    fn corrupt_data_never_selects_an_unconfirmed_origin() {
        let dir = fixture();
        for data in [
            "{broken",
            r#"[{"origin":"http://remote","name":"unsafe","last_used":1}]"#,
        ] {
            fs::write(dir.join("servers.json"), data).unwrap();
            assert!(Servers::open(dir.clone()).unwrap().entries.is_empty());
        }
        assert!(dir.join("servers.corrupt").exists());
        fs::remove_dir_all(dir).unwrap();
    }
}
