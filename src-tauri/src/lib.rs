use std::sync::Mutex;
use tauri::Manager;
use tauri_plugin_shell::process::CommandChild;
use tauri_plugin_shell::ShellExt;

/// Holds the sidecar child process so it stays alive for the app's lifetime.
struct SidecarState(Mutex<Option<CommandChild>>);

/// Port of the API in the address the UI uses (frontend/src/api/ownServer.ts)
/// and the CSP allows. It is fixed here so that a script in the page cannot
/// use `check_server` to look for programs at other ports.
const UI_PORT: &str = "3001";

/// Lets the sidecar binary check who answers at `UI_PORT` and returns its exit
/// code, see server/cmd/server/identity.go. The UI asks for this before it
/// sends a password or a token.
#[tauri::command]
async fn check_server(app: tauri::AppHandle) -> Result<Option<i32>, String> {
    let check = app
        .shell()
        .sidecar("open-clubmanager-server")
        .map_err(|e| e.to_string())?
        .args(["check-port", UI_PORT]);
    let output = check.output().await.map_err(|e| e.to_string())?;
    Ok(output.status.code())
}

#[cfg_attr(mobile, tauri::mobile_entry_point)]
pub fn run() {
    tauri::Builder::default()
        .plugin(tauri_plugin_shell::init())
        .manage(SidecarState(Mutex::new(None)))
        .invoke_handler(tauri::generate_handler![check_server])
        .setup(|app| {
            let sidecar = app.shell().sidecar("open-clubmanager-server")?;
            // `tauri dev` loads the UI from the Vite dev server, whose origin
            // the API only trusts when told so; release builds never do.
            #[cfg(debug_assertions)]
            let sidecar = sidecar.env("CORS_ALLOWED_ORIGINS", "http://localhost:5173");
            let (_rx, child) = sidecar.spawn()?;
            *app.state::<SidecarState>().0.lock().unwrap() = Some(child);
            Ok(())
        })
        .build(tauri::generate_context!())
        .expect("error while building tauri application")
        .run(|app_handle, event| {
            if let tauri::RunEvent::ExitRequested { .. } = event {
                if let Some(child) = app_handle
                    .state::<SidecarState>()
                    .0
                    .lock()
                    .unwrap()
                    .take()
                {
                    let _ = child.kill();
                }
            }
        });
}
