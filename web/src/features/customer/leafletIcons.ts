import L from 'leaflet'
import iconUrl from 'leaflet/dist/images/marker-icon.png'
import iconRetinaUrl from 'leaflet/dist/images/marker-icon-2x.png'
import shadowUrl from 'leaflet/dist/images/marker-shadow.png'

/**
 * Leaflet finds its default marker pictures by reading the stylesheet's URL,
 * which a bundler rewrites, so a plain <Marker> shows a broken image. Pointing
 * the defaults at the bundled assets fixes any marker that does not bring its
 * own icon. (Station markers use their own status icons, see markerIcons.ts.)
 */
Reflect.deleteProperty(L.Icon.Default.prototype, '_getIconUrl')
L.Icon.Default.mergeOptions({ iconUrl, iconRetinaUrl, shadowUrl })
