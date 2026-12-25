import {RouterProvider} from "react-router";
import {router} from "./routes/routes";
import {ThemeProvider} from './theme/ThemeContext';
import {NotificationProvider} from "./context/NotificationContext";
import {AuthProvider} from "./context/AuthContext";
import {CollaborationProvider} from "./context/CollaborationContext";
import RequireOwnServer from "./guards/RequireOwnServer";
import './i18n';
import '@fontsource-variable/space-grotesk';
import '@fontsource-variable/jetbrains-mono';

/**
 * Root application component that composes all application-level providers
 * and renders the router. This follows the standard React/Vite pattern of
 * separating bootstrapping (main.tsx) from the application tree (App.tsx).
 */
export default function App() {
    return (
        <ThemeProvider>
            <RequireOwnServer>
                <NotificationProvider>
                    <AuthProvider>
                        <CollaborationProvider>
                            <RouterProvider router={router}/>
                        </CollaborationProvider>
                    </AuthProvider>
                </NotificationProvider>
            </RequireOwnServer>
        </ThemeProvider>
    );
}
