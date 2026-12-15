import { Eye, EyeOff, History, Map, Menu, ScanLine, User, Wallet, X, type LucideProps } from 'lucide-react'

/**
 * Line icons (lucide, 24×24, currentColor), one family for the whole app.
 * Decorative: always paired with a text label. Screens import the icons only
 * they use straight from lucide-react, so each one ships with its screen.
 */
export type P = LucideProps
export const MapIcon = Map
export const WalletIcon = Wallet
export const ScanIcon = ScanLine
export const HistoryIcon = History
export const UserIcon = User
export const MenuIcon = Menu
export const CloseIcon = X
export const EyeIcon = Eye
export const EyeOffIcon = EyeOff
