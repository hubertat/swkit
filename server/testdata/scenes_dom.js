// Minimal DOM stub for running the real Scene Studio (web_static/scenes.js)
// or control page script (control_static/control.js) under node, for the Go
// tests in web_static_scenes_test.go. It implements only what those use: elements, text nodes, attributes, classes,
// events, <dialog>, a small selector matcher (compound selectors and
// comma lists, no combinators) and a scripted fetch. It is not a browser:
// layout is fixed and nothing is painted.
//
// Usage: node scenes_dom.js <script.js> <scenario.js>
// The scenario is the body of an async function with T (helpers below) in
// scope; whatever it returns is printed as JSON.
'use strict';

const fs = require('fs');
const vm = require('vm');

// ---------- time: a controllable monotonic and wall clock ----------
const realDateNow = Date.now.bind(Date);
const clock = { mono: 1000, wallBase: realDateNow(), skew: 0 };
globalThis.performance = { now: () => clock.mono };
Date.now = () => clock.wallBase + clock.mono + clock.skew;

// ---------- nodes ----------
class Node {
    constructor() { this.childNodes = []; this.parentNode = null; }
    get parentElement() { return this.parentNode instanceof Element ? this.parentNode : null; }
    get firstChild() { return this.childNodes[0] || null; }
    get textContent() { return this.childNodes.map(c => c.textContent).join(''); }
    set textContent(v) { this.replaceChildren(); if (v !== '' && v != null) this.appendChild(new Text(String(v))); }
    appendChild(c) {
        if (c.parentNode) c.remove();
        c.parentNode = this;
        this.childNodes.push(c);
        return c;
    }
    append(...cs) { cs.forEach(c => this.appendChild(typeof c === 'string' ? new Text(c) : c)); }
    replaceChildren(...cs) {
        this.childNodes.forEach(c => { c.parentNode = null; });
        this.childNodes = [];
        cs.forEach(c => this.appendChild(typeof c === 'string' ? new Text(c) : c));
    }
    remove() {
        const p = this.parentNode;
        if (!p) return;
        p.childNodes = p.childNodes.filter(c => c !== this);
        this.parentNode = null;
    }
    contains(n) {
        for (; n; n = n.parentNode) if (n === this) return true;
        return false;
    }
}

class Text extends Node {
    constructor(data) { super(); this.data = data; }
    get textContent() { return this.data; }
    set textContent(v) { this.data = String(v); }
}

class Event {
    constructor(type, init) {
        this.type = type;
        this.bubbles = !!(init && init.bubbles);
        this.defaultPrevented = false;
        this.stopped = false;
        Object.assign(this, init || {});
    }
    preventDefault() { this.defaultPrevented = true; }
    stopPropagation() { this.stopped = true; }
}

function parseCompound(sel) {
    const parts = { tag: null, classes: [], ids: [], attrs: [], nots: [] };
    let s = sel.trim();
    if (/\s/.test(s.replace(/\[[^\]]*\]/g, '').replace(/\([^)]*\)/g, ''))) throw new Error('combinators are not supported: ' + sel);
    let m;
    if ((m = /^[a-zA-Z][a-zA-Z0-9-]*/.exec(s))) { parts.tag = m[0].toLowerCase(); s = s.slice(m[0].length); }
    while (s) {
        if ((m = /^\.([\w-]+)/.exec(s))) parts.classes.push(m[1]);
        else if ((m = /^#([\w-]+)/.exec(s))) parts.ids.push(m[1]);
        else if ((m = /^\[([\w-]+)(?:=(?:"([^"]*)"|'([^']*)'|([^\]]*)))?\]/.exec(s))) {
            const v = m[2] !== undefined ? m[2] : m[3] !== undefined ? m[3] : m[4];
            parts.attrs.push([m[1], v]);
        } else if ((m = /^:not\(([^)]*\)?)\)/.exec(s))) parts.nots.push(parseCompound(m[1]));
        else throw new Error('unsupported selector: ' + sel);
        s = s.slice(m[0].length);
    }
    return parts;
}

function matches(el, c) {
    if (c.tag && el.tagName.toLowerCase() !== c.tag) return false;
    if (c.classes.some(k => !el.classList.contains(k))) return false;
    if (c.ids.some(i => el.getAttribute('id') !== i)) return false;
    if (c.attrs.some(([a, v]) => !el.hasAttribute(a) || (v !== undefined && el.getAttribute(a) !== v))) return false;
    if (c.nots.some(n => matches(el, n))) return false;
    return true;
}

class ClassList {
    constructor(el) { this.el = el; }
    list() { return (this.el.className || '').split(/\s+/).filter(Boolean); }
    contains(k) { return this.list().includes(k); }
    add(...ks) { const l = this.list(); ks.forEach(k => { if (!l.includes(k)) l.push(k); }); this.el.className = l.join(' '); }
    remove(...ks) { this.el.className = this.list().filter(k => !ks.includes(k)).join(' '); }
    toggle(k, force) {
        const on = force === undefined ? !this.contains(k) : !!force;
        if (on) this.add(k); else this.remove(k);
        return on;
    }
}

class Element extends Node {
    constructor(tag) {
        super();
        this.tagName = tag.toUpperCase();
        this.attributes = new Map();
        this.className = '';
        this.listeners = {};
        this.classList = new ClassList(this);
        const style = {};
        style.setProperty = (k, v) => { style[k] = v; };
        this.style = style;
        this.dataset = {};
        this.scrollLeft = 0;
        this.open = false;
        this.title = '';
    }
    setAttribute(k, v) { if (k === 'class') this.className = String(v); else this.attributes.set(k, String(v)); }
    getAttribute(k) { return k === 'class' ? this.className : (this.attributes.has(k) ? this.attributes.get(k) : null); }
    hasAttribute(k) { return k === 'class' ? !!this.className : this.attributes.has(k); }
    removeAttribute(k) { this.attributes.delete(k); }
    get id() { return this.getAttribute('id') || ''; }
    set id(v) { this.setAttribute('id', v); }
    get hidden() { return this.hasAttribute('hidden'); }
    set hidden(v) { if (v) this.setAttribute('hidden', ''); else this.removeAttribute('hidden'); }
    get disabled() { return this.hasAttribute('disabled'); }
    set disabled(v) { if (v) this.setAttribute('disabled', ''); else this.removeAttribute('disabled'); }
    get checked() { return this._checked !== undefined ? this._checked : this.hasAttribute('checked'); }
    set checked(v) { this._checked = !!v; }
    get selected() { return this._selected !== undefined ? this._selected : this.hasAttribute('selected'); }
    set selected(v) { this._selected = !!v; }
    get options() { return this.querySelectorAll('option'); }
    get value() {
        if (this.tagName === 'SELECT') {
            const os = this.options;
            const o = os.find(x => x.selected) || os[0];
            return o ? o.value : '';
        }
        if (this.tagName === 'OPTION') return this.hasAttribute('value') ? this.getAttribute('value') : this.textContent;
        if (this._value !== undefined) return this._value;
        return this.hasAttribute('value') ? this.getAttribute('value') : '';
    }
    set value(v) {
        if (this.tagName === 'SELECT') { this.options.forEach(o => { o.selected = o.value === String(v); }); return; }
        this._value = String(v);
    }
    set innerHTML(v) { this.replaceChildren(); this._html = String(v); }
    get innerHTML() { return this._html || ''; }
    get children() { return this.childNodes.filter(c => c instanceof Element); }
    addEventListener(t, f) { (this.listeners[t] = this.listeners[t] || []).push(f); }
    removeEventListener(t, f) { this.listeners[t] = (this.listeners[t] || []).filter(x => x !== f); }
    dispatchEvent(ev) {
        ev.target = ev.target || this;
        for (let n = this; n; n = n.parentNode) {
            ev.currentTarget = n;
            ((n.listeners && n.listeners[ev.type]) || []).slice().forEach(f => f.call(n, ev));
            if (ev.stopped || !ev.bubbles) break;
        }
        return !ev.defaultPrevented;
    }
    click() { if (this.disabled) return; this.dispatchEvent(new Event('click', { bubbles: true })); }
    // focus moves focus here. As in a browser, the element losing focus
    // first gets change (when it is a field whose value changed since it
    // got focus or since its last change) and then blur.
    focus() {
        const prev = document.activeElement;
        if (prev === this) return;
        document.activeElement = this;
        if (prev && prev.dispatchEvent) { prev._commit(); prev.dispatchEvent(new Event('blur')); }
        this._focusValue = this.value;
    }
    blur() { if (document.activeElement === this) { document.activeElement = null; this._commit(); this.dispatchEvent(new Event('blur')); } }
    _commit() {
        if (!/^(INPUT|TEXTAREA|SELECT)$/.test(this.tagName) || this.getAttribute('type') === 'checkbox') return;
        if (this._focusValue !== undefined && this.value !== this._focusValue) {
            this._focusValue = this.value;
            this.dispatchEvent(new Event('change', { bubbles: true }));
        }
    }
    select() {}
    setPointerCapture() {}
    getBoundingClientRect() { return { left: 0, top: 0, right: 600, bottom: 40, width: 600, height: 40 }; }
    get clientWidth() { return 600; }
    get offsetWidth() { return 600; }
    showModal() { this.open = true; }
    close() { if (!this.open) return; this.open = false; this.dispatchEvent(new Event('close')); }
    descendants() {
        const out = [];
        const walk = n => n.childNodes.forEach(c => { if (c instanceof Element) { out.push(c); walk(c); } });
        walk(this);
        return out;
    }
    querySelectorAll(sel) {
        const cs = sel.split(',').map(parseCompound);
        return this.descendants().filter(el => cs.some(c => matches(el, c)));
    }
    querySelector(sel) { return this.querySelectorAll(sel)[0] || null; }
}

class Document extends Element {
    constructor() {
        super('#document');
        this.activeElement = null;
        this.hidden = false;
        this.documentElement = new Element('html');
        this.appendChild(this.documentElement);
        this.body = new Element('body');
        this.documentElement.appendChild(this.body);
    }
    createElement(tag) { return new Element(tag); }
    createTextNode(s) { return new Text(String(s)); }
    getElementById(id) { return this.descendants().find(e => e.getAttribute('id') === id) || null; }
}

globalThis.Node = Node;
globalThis.Text = Text;
globalThis.Element = Element;
globalThis.Event = Event;
globalThis.document = new Document();
globalThis.window = globalThis;
globalThis.location = { search: '' };
const confirms = [];
globalThis.confirm = msg => { confirms.push(msg); return T.confirmAnswer; };
globalThis.alert = () => {};
const winListeners = {};
globalThis.addEventListener = (t, f) => { (winListeners[t] = winListeners[t] || []).push(f); };

// ---------- fetch ----------
const requests = [];
globalThis.fetch = async function (url, opts) {
    const req = { url: String(url), method: (opts && opts.method) || 'GET', body: opts && opts.body ? JSON.parse(opts.body) : null };
    requests.push(req);
    const r = await T.route(req);
    const status = r.status || 200;
    return { ok: status >= 200 && status < 300, status: status, json: async () => r.body };
};

const page = document.createElement('div');
page.setAttribute('id', 'page-content');
document.body.appendChild(page);

// ---------- helpers for scenarios ----------
const T = {
    confirmAnswer: true,
    confirms: confirms,
    requests: requests,
    route: async () => ({ status: 404, body: {} }),
    clock: clock,
    // advance moves the monotonic and wall clocks together.
    advance(ms) { clock.mono += ms; },
    // skewWall moves only this browser's wall clock (Date.now).
    skewWall(ms) { clock.skew += ms; },
    sleep(ms) { return new Promise(r => setTimeout(r, ms)); },
    async settle() { for (let i = 0; i < 5; i++) await new Promise(r => setImmediate(r)); },
    root: page,
    all(sel, scope) { return (scope || document).querySelectorAll(sel); },
    one(sel, scope) { return (scope || document).querySelector(sel); },
    dialog() { return document.querySelector('dialog'); },
    // byText finds the elements of a tag whose text contains text.
    byText(tag, text, scope) { return (scope || document).querySelectorAll(tag).filter(e => e.textContent.indexOf(text) >= 0); },
    button(text, scope) {
        const b = T.byText('button', text, scope);
        if (!b.length) throw new Error('no button "' + text + '" in ' + ((scope || document).textContent).slice(0, 400));
        return b[0];
    },
    byLabel(label, scope) {
        const e = (scope || document).querySelector('[aria-label="' + label + '"]');
        if (!e) throw new Error('nothing labelled "' + label + '"');
        return e;
    },
    type(el, value) { el.focus(); el.value = value; el.dispatchEvent(new Event('input', { bubbles: true })); },
    change(el, value) { if (value !== undefined) el.value = value; el._focusValue = el.value; el.dispatchEvent(new Event('change', { bubbles: true })); },
    // press is a pointer press on el in the browser's order: pointerdown and
    // mousedown, focus moves to el (so the field that had it gets change and
    // blur), then pointerup, mouseup and click. A browser sends no click to
    // an element removed from the document in between: press then returns
    // false and nothing is clicked.
    press(el) {
        el.dispatchEvent(new Event('pointerdown', { bubbles: true }));
        el.dispatchEvent(new Event('mousedown', { bubbles: true }));
        el.focus();
        if (!document.contains(el)) return false;
        el.dispatchEvent(new Event('pointerup', { bubbles: true }));
        el.dispatchEvent(new Event('mouseup', { bubbles: true }));
        el.click();
        return true;
    },
    render(state) { window.swkitScenes.render(state || { devices: [] }); },
    // posts returns the bodies of the POSTs to url.
    posts(url) { return requests.filter(r => r.method === 'POST' && r.url === url).map(r => r.body); },
    gets(prefix) { return requests.filter(r => r.method === 'GET' && r.url.indexOf(prefix) === 0); },
};
globalThis.T = T;

const [scriptPath, scenarioPath] = process.argv.slice(2);
vm.runInThisContext(fs.readFileSync(scriptPath, 'utf8'), { filename: scriptPath });
const scenario = new Function('T', 'return (async function () {\n' + fs.readFileSync(scenarioPath, 'utf8') + '\n})();');
scenario(T).then(out => {
    process.stdout.write(JSON.stringify(out === undefined ? null : out));
    process.exit(0);
}, err => {
    process.stderr.write(String(err && err.stack || err));
    process.exit(1);
});
