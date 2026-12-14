/**
 * jsdom has no layout engine: every element is 0×0, so Leaflet would draw a
 * map with no area and place no marker. These shims give only Leaflet's own
 * container a size, and are the only jsdom workaround the map needs (the
 * tile <img>s are never fetched by jsdom, and Leaflet's pointer handling is
 * not exercised).
 */
const SIZE = { width: 800, height: 600 }

function isLeafletContainer(el: Element) {
  return el.classList.contains('leaflet-container')
}

Object.defineProperty(HTMLElement.prototype, 'clientWidth', {
  configurable: true,
  get(this: HTMLElement) {
    return isLeafletContainer(this) ? SIZE.width : 0
  },
})
Object.defineProperty(HTMLElement.prototype, 'clientHeight', {
  configurable: true,
  get(this: HTMLElement) {
    return isLeafletContainer(this) ? SIZE.height : 0
  },
})
