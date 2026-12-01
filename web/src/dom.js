// Tiny DOM helpers. Manifest data (IDs, labels, types, titles) is untrusted, so
// it only ever reaches the page as text nodes or attribute values: nothing in
// this app assigns innerHTML.

const SVG_NS = 'http://www.w3.org/2000/svg';

function applyAttributes(node, attributes) {
  for (const [key, value] of Object.entries(attributes)) {
    if (value === undefined || value === null || value === false) continue;
    if (key === 'dataset') {
      Object.assign(node.dataset, value);
    } else if (key.startsWith('on') && typeof value === 'function') {
      node.addEventListener(key.slice(2), value);
    } else {
      node.setAttribute(key, value === true ? '' : String(value));
    }
  }
}

function appendChildren(node, children) {
  for (const child of children.flat(Infinity)) {
    if (child === undefined || child === null || child === false) continue;
    node.append(child instanceof Node ? child : document.createTextNode(String(child)));
  }
}

/** Create an HTML element; string children become text nodes. */
export function el(tag, attributes = {}, ...children) {
  const node = document.createElement(tag);
  applyAttributes(node, attributes);
  appendChildren(node, children);
  return node;
}

/** Create an SVG element; string children become text nodes. */
export function svgEl(tag, attributes = {}, ...children) {
  const node = document.createElementNS(SVG_NS, tag);
  applyAttributes(node, attributes);
  appendChildren(node, children);
  return node;
}

/** Clone the first element of a <template> and collect its [data-ref] nodes. */
export function instantiate(templateId) {
  const template = document.getElementById(templateId);
  const root = template.content.firstElementChild.cloneNode(true);
  const refs = {};
  for (const node of root.querySelectorAll('[data-ref]')) refs[node.dataset.ref] = node;
  for (const slot of root.querySelectorAll('[data-slot="brand"]')) {
    slot.replaceWith(document.getElementById('tpl-brand').content.firstElementChild.cloneNode(true));
  }
  return { root, refs };
}

/** Respect the user's reduced-motion preference for camera flights and pulses. */
export function prefersReducedMotion() {
  return window.matchMedia?.('(prefers-reduced-motion: reduce)').matches ?? false;
}
