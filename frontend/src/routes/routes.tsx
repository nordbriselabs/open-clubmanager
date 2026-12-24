import { createBrowserRouter, Navigate } from "react-router-dom";
import NotFound from "../pages/NotFound";
import MainLayout from "../layouts/MainLayout";
import Dashboard from "../pages/dashboard/Dashboard";
import Members from "../pages/members/Members";
import MemberMail from "../pages/members/MemberMail";
import {Finance} from "../pages/finance/Finance";
import { Settings } from "../pages/settings/Settings";
import PrintTemplateSettings from "../pages/settings/PrintTemplateSettings";
import Profile from "../pages/profile/Profile";
import {EntitiesPage} from "../pages/entities/EntitiesPage";
import Login from "../pages/login/Login";
import ForgotPassword from "../pages/login/ForgotPassword";
import ResetPassword from "../pages/login/ResetPassword";
import Setup from "../pages/setup/Setup";
import { RequireAuth } from "../guards/RequireAuth";
import { RequireRole } from "../guards/RequireRole";
import History from "../pages/history/History";
import Users from "../pages/users/Users";
import Inventory from "../pages/inventory/Inventory";
import Tasks from "../pages/tasks/Tasks";
import Events from "../pages/events/Events";
import Attendance from "../pages/attendance/Attendance";
import Assemblies from "../pages/assemblies/Assemblies";
import Reports from "../pages/reports/Reports";
import Households from "../pages/households/Households";
import Honors from "../pages/honors/Honors";
import Qualifications from "../pages/qualifications/Qualifications";
import AdminAccountOnly from "../pages/collaboration/AdminAccountOnly";
import CollaborationSettings from "../pages/collaboration/CollaborationSettings";
import CreateClubWizard from "../pages/collaboration/CreateClubWizard";
import JoinClubWizard from "../pages/collaboration/JoinClubWizard";
import RecoverWizard from "../pages/collaboration/RecoverWizard";
import Conflicts from "../pages/collaboration/Conflicts";
import Purges from "../pages/collaboration/Purges";

export const router = createBrowserRouter([
    {
    path: "/login",
    element: <Login />,
  },
  {
    path: "/forgot-password",
    element: <ForgotPassword />,
  },
  {
    path: "/reset-password",
    element: <ResetPassword />,
  },
  {
    path: "/setup",
    element: <Setup />,
  },
  {
        path: "/",
        element: <MainLayout />,
        children: [
            {
                index: true,
                element: <Navigate to="/dashboard" replace />,
            },
            {
        path: "dashboard",
        element: (
          <RequireAuth>
            <Dashboard />
          </RequireAuth>
        ),
            },
            {
        path: "members",
        element: (
          <RequireAuth>
            <Members />
          </RequireAuth>
        ),
            },
            {
        path: "members/mail",
        element: (
          <RequireAuth>
            <MemberMail />
          </RequireAuth>
        ),
            },
            {
        path: "finance",
        element: (
          <RequireAuth>
            <Finance />
          </RequireAuth>
        ),
            },
            {
        path: "settings",
        element: (
          <RequireAuth>
            <Settings />
          </RequireAuth>
        ),
            },
            {
        path: "settings/print-template",
        element: (
          <RequireAuth>
            <PrintTemplateSettings />
          </RequireAuth>
        ),
            },
            {
        path: "profile",
        element: (
          <RequireAuth>
            <Profile />
          </RequireAuth>
        ),
            },
            {
        path: "entities",
        element: (
          <RequireAuth>
            <EntitiesPage />
          </RequireAuth>
        ),
            },
            {
        path: "history",
        element: (
          <RequireAuth>
            <History />
          </RequireAuth>
        ),
            },
            {
        path: "inventory",
        element: (
          <RequireAuth>
            <Inventory />
          </RequireAuth>
        ),
            },
            {
        path: "honors",
        element: (
          <RequireAuth>
            <Honors />
          </RequireAuth>
        ),
            },
            {
        path: "qualifications",
        element: (
          <RequireAuth>
            <RequireRole roles={["ADMIN", "SECRETARY"]}>
              <Qualifications />
            </RequireRole>
          </RequireAuth>
        ),
            },
            {
        path: "tasks",
        element: (
          <RequireAuth>
            <Tasks />
          </RequireAuth>
        ),
            },
            {
        path: "events",
        element: (
          <RequireAuth>
            <Events />
          </RequireAuth>
        ),
            },
            {
        path: "attendance",
        element: (
          <RequireAuth>
            <Attendance />
          </RequireAuth>
        ),
            },
            {
        path: "assemblies",
        element: (
          <RequireAuth>
            <Assemblies />
          </RequireAuth>
        ),
            },
            {
        path: "reports",
        element: (
          <RequireAuth>
            <Reports />
          </RequireAuth>
        ),
            },
            {
        path: "households",
        element: (
          <RequireAuth>
            <Households />
          </RequireAuth>
        ),
            },
            {
        path: "users",
        element: (
          <RequireAuth>
            <RequireRole roles={["ADMIN"]}>
              <Users />
            </RequireRole>
          </RequireAuth>
        ),
            },
            {
        path: "collaboration",
        element: (
          <RequireAuth>
            <CollaborationSettings />
          </RequireAuth>
        ),
            },
            {
        path: "collaboration/create",
        element: (
          <RequireAuth>
            <AdminAccountOnly><CreateClubWizard /></AdminAccountOnly>
          </RequireAuth>
        ),
            },
            {
        path: "collaboration/join",
        element: (
          <RequireAuth>
            <AdminAccountOnly><JoinClubWizard /></AdminAccountOnly>
          </RequireAuth>
        ),
            },
            {
        path: "collaboration/recover",
        element: (
          <RequireAuth>
            <AdminAccountOnly><RecoverWizard /></AdminAccountOnly>
          </RequireAuth>
        ),
            },
            {
        path: "collaboration/conflicts",
        element: (
          <RequireAuth>
            <Conflicts />
          </RequireAuth>
        ),
            },
            {
        path: "collaboration/purges",
        element: (
          <RequireAuth>
            <Purges />
          </RequireAuth>
        ),
            },
            {
                path: "*",
        element: <NotFound />,
      },
    ],
  },
]);
