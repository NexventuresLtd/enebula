import { lazy, Suspense, type ReactNode } from 'react'
import { createBrowserRouter, type RouteObject } from 'react-router'
import { CustomerShell } from '../components/CustomerShell'
import { LoadingBlock } from '../components/Skeleton'
import { LegalLayout } from '../legal/LegalLayout'
import { AppRoot } from './AppRoot'
import { PublicOnly, RequireArea, RequirePermission } from './guards'
import { NotFound } from './NotFound'

// Staff and partner frames stay out of the customer's first download.
const AdminShell = lazy(() => import('../components/AdminShell').then((m) => ({ default: m.AdminShell })))
const PartnerShell = lazy(() => import('../components/PartnerShell').then((m) => ({ default: m.PartnerShell })))
const SignIn = lazy(() => import('../features/auth/SignIn'))
const EmailCode = lazy(() => import('../features/auth/EmailCode'))
const StaffSignIn = lazy(() => import('../features/auth/StaffSignIn'))
const ChangePasswordRequired = lazy(() => import('../features/auth/ChangePasswordRequired'))
const StaffPassword = lazy(() => import('../features/auth/StaffPassword'))
const Terms = lazy(() => import('../legal/Terms'))
const Privacy = lazy(() => import('../legal/Privacy'))
// The map pulls in Leaflet: loaded only when the customer opens it.
const MapPage = lazy(() => import('../features/customer/MapPage'))
const StationDetail = lazy(() => import('../features/customer/StationDetail'))
const QrLanding = lazy(() => import('../features/customer/QrLanding'))
const Scan = lazy(() => import('../features/customer/Scan'))
const Wallet = lazy(() => import('../features/customer/Wallet'))
const PinSettings = lazy(() => import('../features/customer/PinSettings'))
const TopUp = lazy(() => import('../features/customer/TopUp'))
const Charge = lazy(() => import('../features/customer/Charge'))
const StationCharge = lazy(() => import('../features/customer/StationCharge'))
// The live session and the receipt are their own chunks, fetched when a session or receipt is opened.
const LiveSession = lazy(() => import('../features/customer/LiveSession'))
const Account = lazy(() => import('../features/customer/Account'))
const Receipt = lazy(() => import('../features/customer/Receipt'))
const History = lazy(() => import('../features/customer/History'))

// Admin and partner screens are their own chunks (recharts is only in the dashboard's).
const AdminDashboard = lazy(() => import('../features/admin/Dashboard'))
const AdminChargers = lazy(() => import('../features/admin/Chargers'))
const AdminStations = lazy(() => import('../features/admin/Stations'))
const AdminSessions = lazy(() => import('../features/admin/Sessions'))
const AdminAlerts = lazy(() => import('../features/admin/Alerts'))
const AdminPayments = lazy(() => import('../features/admin/Payments'))
const AdminCustomers = lazy(() => import('../features/admin/Customers'))
const AdminUsers = lazy(() => import('../features/admin/Users'))
const AdminOrganizations = lazy(() => import('../features/admin/Organizations'))
const AdminTariffs = lazy(() => import('../features/admin/Tariffs'))
const AdminAudit = lazy(() => import('../features/admin/AuditLog'))
const PartnerSummary = lazy(() => import('../features/partner/Summary'))
const PartnerChargers = lazy(() => import('../features/partner/Chargers'))
const PartnerSessions = lazy(() => import('../features/partner/Sessions'))
const AdminChargerDetail = lazy(() => import('../features/admin/ChargerDetail'))

const page = (node: ReactNode) => <Suspense fallback={<LoadingBlock />}>{node}</Suspense>
const perm = (permission: string, node: ReactNode) => <RequirePermission permission={permission}>{node}</RequirePermission>

/** The complete route table. */
export const routes: RouteObject[] = [
  {
    element: <AppRoot />,
    children: [
      // Public legal pages (no sign-in).
      {
        element: <LegalLayout />,
        children: [
          { path: 'terms', element: page(<Terms />) },
          { path: 'privacy', element: page(<Privacy />) },
        ],
      },

      // Sign-in pages.
      {
        element: <PublicOnly />,
        children: [
          { path: 'signin', element: page(<SignIn />) },
          { path: 'staff/signin', element: page(<StaffSignIn />) },
          { path: 'signin/email', element: page(<EmailCode key="login" purpose="login" />) },
          { path: 'forgot', element: page(<EmailCode key="reset" purpose="reset" />) },
        ],
      },

      // The forced "choose a new password" step (any signed-in account with a temporary password).
      { path: 'password/change', element: page(<ChangePasswordRequired />) },

      // Customer app.
      {
        element: <CustomerShell />,
        children: [
          // Public: discovery and QR landing.
          // The map fills the screen (the shell drops its column and padding for it).
          { index: true, element: page(<MapPage />), handle: { fullBleed: true } },
          { path: 'stations/:id', element: page(<StationDetail />) },
          { path: 'c/:token', element: page(<QrLanding />) },
          { path: 'scan', element: page(<Scan />) },
          // Charging: staff may see a station's connectors; paying needs a customer account.
          { element: <RequireArea area="customer" others="view" />, children: [{ path: 'stations/:id/charge', element: page(<StationCharge />) }] },
          { element: <RequireArea area="customer" others="explain" />, children: [{ path: 'charge/:connectorId', element: page(<Charge />) }] },
          // Signed-in customers only.
          {
            element: <RequireArea area="customer" />,
            children: [
              { path: 'wallet', element: page(<Wallet />) },
              { path: 'wallet/topup', element: page(<TopUp />) },
              { path: 'wallet/pin', element: page(<PinSettings />) },
              { path: 'session/:id', element: page(<LiveSession />) },
              { path: 'receipts/:id', element: page(<Receipt />) },
              { path: 'history', element: page(<History />) },
              { path: 'account', element: page(<Account />) },
            ],
          },
        ],
      },

      // Admin console (Enebula staff roles).
      {
        path: 'admin',
        element: <RequireArea area="admin" />,
        children: [
          {
            element: page(<AdminShell />),
            children: [
              { index: true, element: page(<AdminDashboard />) },
              { path: 'stations', element: perm('chargers:read', page(<AdminStations />)) },
              { path: 'chargers', element: perm('chargers:read', page(<AdminChargers />)) },
              { path: 'chargers/:id', element: perm('chargers:read', page(<AdminChargerDetail />)) },
              { path: 'sessions', element: perm('chargers:read', page(<AdminSessions />)) },
              { path: 'alerts', element: perm('chargers:read', page(<AdminAlerts />)) },
              { path: 'payments', element: perm('finance:read', page(<AdminPayments />)) },
              { path: 'customers', element: perm('customers:read', page(<AdminCustomers />)) },
              { path: 'users', element: perm('orgs:write', page(<AdminUsers />)) },
              { path: 'organizations', element: perm('tariffs:write', page(<AdminOrganizations />)) },
              { path: 'tariffs', element: perm('tariffs:write', page(<AdminTariffs />)) },
              { path: 'password', element: page(<StaffPassword />) },
              { path: 'audit', element: perm('audit:read', page(<AdminAudit />)) },
            ],
          },
        ],
      },

      // Partner portal (partner_admin, partner_staff).
      {
        path: 'partner',
        element: <RequireArea area="partner" />,
        children: [
          {
            element: page(<PartnerShell />),
            children: [
              { index: true, element: page(<PartnerSummary />) },
              { path: 'chargers', element: page(<PartnerChargers />) },
              { path: 'sessions', element: page(<PartnerSessions />) },
              { path: 'password', element: page(<StaffPassword />) },
            ],
          },
        ],
      },

      { path: '*', element: <NotFound /> },
    ],
  },
]

export function createAppRouter() {
  return createBrowserRouter(routes)
}
