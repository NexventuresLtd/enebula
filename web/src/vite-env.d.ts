/// <reference types="vite/client" />
/// <reference types="leaflet.markercluster" />

interface ImportMetaEnv {
  /** "lat,lng" the map is centred on when the device gives no location. Default: Kigali. */
  readonly VITE_DEFAULT_MAP_CENTER?: string
}
