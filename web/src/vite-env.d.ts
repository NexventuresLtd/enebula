/// <reference types="vite/client" />
/// <reference types="leaflet.markercluster" />

interface ImportMetaEnv {
  /** "lat,lng" the map is centred on when the device gives no location. Default: Kigali. */
  readonly VITE_DEFAULT_MAP_CENTER?: string
  /** https tile URL template ({z}, {x}, {y}) for the satellite layer. Default: Esri World Imagery. */
  readonly VITE_SATELLITE_TILE_URL?: string
  /** Plain-text credit for the satellite layer; replaces the default Esri credit. */
  readonly VITE_SATELLITE_ATTRIBUTION?: string
  /** Smallest top-up in whole RWF the form offers; should match the API's MIN_TOPUP_RWF. Default: 5000. */
  readonly VITE_MIN_TOPUP_RWF?: string
}
