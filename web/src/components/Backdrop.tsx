/** The soft coloured light behind a page. Its parent must be `isolate`. */
export function Backdrop() {
  return <div aria-hidden="true" className="app-backdrop pointer-events-none fixed inset-0 -z-10" />
}
