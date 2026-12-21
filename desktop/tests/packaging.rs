// Packaging guards. Automatic updates stay off until distribution is approved:
// without an updater there is no update channel that could accept an invalid
// or unsigned update. Adding one must come with a pinned public key and tests
// that reject bad signatures, so these checks fail until that work is done.
use serde_json::Value;

const CONFIG: &str = include_str!("../tauri.conf.json");
const LOCKFILE: &str = include_str!("../Cargo.lock");
const CAPABILITY: &str = include_str!("../capabilities/connect.json");

fn config() -> Value {
    serde_json::from_str(CONFIG).expect("tauri.conf.json is valid JSON")
}

#[test]
fn updater_is_not_built_or_configured() {
    let config = config();
    assert!(
        !LOCKFILE.contains("name = \"tauri-plugin-updater\""),
        "the updater plugin must not be a dependency"
    );
    assert!(config["plugins"].get("updater").is_none());
    assert_eq!(
        config["bundle"]["createUpdaterArtifacts"],
        Value::Bool(false)
    );
    assert!(!CAPABILITY.contains("updater"));
}

#[test]
fn bundles_linux_and_macos_packages() {
    let config = config();
    let targets: Vec<&str> = config["bundle"]["targets"]
        .as_array()
        .expect("explicit bundle targets")
        .iter()
        .map(|target| target.as_str().unwrap())
        .collect();
    assert_eq!(targets, ["appimage", "deb", "app", "dmg"]);
}

#[test]
fn keeps_the_identifier_that_names_saved_server_data() {
    // The config directory holding servers.json and per-server profiles is named
    // after this identifier, so changing it would orphan saved servers.
    assert_eq!(config()["identifier"], "com.leehosanganson.factory.desktop");
}
