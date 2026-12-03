export type HTMLCardRequestKind = 'reply' | 'open';

export interface HTMLCardRequest {
  kind: HTMLCardRequestKind;
  text: string;
  url: string;
}

export const HTML_CARD_MIN_HEIGHT: number = 160;
export const HTML_CARD_MAX_HEIGHT: number = 640;
export const HTML_CARD_DEFAULT_HEIGHT: number = 320;
export const HTML_CARD_MAX_REPLY: number = 2000;
export const HTML_CARD_MAX_URL: number = 4096;
export const HTML_CARD_MAX_BUDGET: number = 2;

const MAX_BRIDGE_PAYLOAD_LENGTH: number = 32768;

export function clampHTMLCardHeight(height?: number): number {
  if (height === undefined || !Number.isFinite(height)) return HTML_CARD_DEFAULT_HEIGHT;
  const rounded = Math.round(height);
  if (rounded < HTML_CARD_MIN_HEIGHT) return HTML_CARD_MIN_HEIGHT;
  if (rounded > HTML_CARD_MAX_HEIGHT) return HTML_CARD_MAX_HEIGHT;
  return rounded;
}

export function isAllowedSandboxSubresourceUrl(rawUrl: string): boolean {
  if (!rawUrl) return false;
  const trimmed = rawUrl.trim();
  const lower = trimmed.toLowerCase();
  return lower === 'about:blank' || lower.startsWith('data:') || lower.startsWith('blob:');
}

export function isSandboxInitialLoadUrl(rawUrl: string): boolean {
  if (!rawUrl) return false;
  const lower = rawUrl.trim().toLowerCase();
  return lower === 'about:blank' || lower.startsWith('data:text/html');
}

const B64_ALPHABET: string = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/';

/** Encode an HTML document as UTF-8 Base64 so ArkWeb `loadData` never truncates at `#` or `%` in inline CSS/HTML. */
export function encodeHtmlUtf8Base64(text: string): string {
  const bytes: number[] = [];
  for (let i = 0; i < text.length; i++) {
    const code = text.charCodeAt(i);
    if (code < 0x80) {
      bytes.push(code);
    } else if (code < 0x800) {
      bytes.push(0xc0 | (code >> 6), 0x80 | (code & 0x3f));
    } else if (code >= 0xd800 && code <= 0xdbff && i + 1 < text.length) {
      const low = text.charCodeAt(i + 1);
      if (low >= 0xdc00 && low <= 0xdfff) {
        const cp = 0x10000 + ((code - 0xd800) << 10) + (low - 0xdc00);
        bytes.push(
          0xf0 | (cp >> 18),
          0x80 | ((cp >> 12) & 0x3f),
          0x80 | ((cp >> 6) & 0x3f),
          0x80 | (cp & 0x3f)
        );
        i++;
      } else {
        bytes.push(0xef, 0xbf, 0xbd);
      }
    } else {
      bytes.push(0xe0 | (code >> 12), 0x80 | ((code >> 6) & 0x3f), 0x80 | (code & 0x3f));
    }
  }
  let out = '';
  for (let i = 0; i < bytes.length; i += 3) {
    const b0 = bytes[i];
    const hasB1 = i + 1 < bytes.length;
    const hasB2 = i + 2 < bytes.length;
    const b1 = hasB1 ? bytes[i + 1] : 0;
    const b2 = hasB2 ? bytes[i + 2] : 0;
    const triplet = (b0 << 16) | (b1 << 8) | b2;
    out += B64_ALPHABET.charAt((triplet >> 18) & 0x3f);
    out += B64_ALPHABET.charAt((triplet >> 12) & 0x3f);
    out += hasB1 ? B64_ALPHABET.charAt((triplet >> 6) & 0x3f) : '=';
    out += hasB2 ? B64_ALPHABET.charAt(triplet & 0x3f) : '=';
  }
  return out;
}

function asRecord(value: Object | null | undefined): Record<string, Object> | undefined {
  if (value === null || value === undefined || typeof value !== 'object' || Array.isArray(value)) {
    return undefined;
  }
  return value as Record<string, Object>;
}

function hasControlCharsExceptWhitespace(text: string): boolean {
  for (let i = 0; i < text.length; i++) {
    const code = text.charCodeAt(i);
    if ((code < 0x20 && code !== 0x09 && code !== 0x0a && code !== 0x0d) || code === 0x7f) {
      return true;
    }
  }
  return false;
}

export function parseHTMLCardBridgeMessage(
  rawJson: string,
  expectedInstance: string,
  isMainFrame: boolean,
  urlAllowed: (rawUrl: string) => boolean
): HTMLCardRequest | undefined {
  if (!isMainFrame || !expectedInstance || !rawJson || rawJson.length > MAX_BRIDGE_PAYLOAD_LENGTH) {
    return undefined;
  }
  let parsed: Object;
  try {
    parsed = JSON.parse(rawJson) as Object;
  } catch (_) {
    return undefined;
  }
  const record = asRecord(parsed);
  if (!record) return undefined;

  const instanceValue = record['instance'];
  if (typeof instanceValue !== 'string' || instanceValue !== expectedInstance) {
    return undefined;
  }

  const kindValue = record['kind'];
  if (kindValue === 'reply') {
    const textValue = record['text'];
    if (typeof textValue !== 'string') return undefined;
    const trimmed = textValue.trim();
    if (!trimmed) return undefined;
    if (Array.from(trimmed).length > HTML_CARD_MAX_REPLY) return undefined;
    if (hasControlCharsExceptWhitespace(trimmed)) return undefined;
    if (trimmed.toLowerCase().includes('persona-action')) return undefined;
    return { kind: 'reply', text: trimmed, url: '' };
  }

  if (kindValue === 'open') {
    const urlValue = record['url'];
    if (typeof urlValue !== 'string') return undefined;
    if (!urlValue || urlValue.length > HTML_CARD_MAX_URL) return undefined;
    if (!urlAllowed(urlValue)) return undefined;
    return { kind: 'open', text: '', url: urlValue };
  }

  return undefined;
}

export function buildSandboxedHTMLDocument(html: string, instance: string, dark: boolean): string {
  const safeNonceJson = JSON.stringify(instance).replace(/</g, '\\u003c').replace(/>/g, '\\u003e');
  const csp = [
    "default-src 'none'",
    "script-src 'unsafe-inline' 'unsafe-eval' data: blob:",
    "style-src 'unsafe-inline' data: blob:",
    "img-src data: blob:",
    "font-src data: blob:",
    "media-src data: blob:",
    "connect-src 'none'",
    "frame-src 'none'",
    "object-src 'none'",
    "base-uri 'none'",
    "form-action 'none'"
  ].join('; ');

  const colorScheme = dark ? 'dark' : 'light';
  const textColor = dark ? '#F2F4F7' : '#111827';
  const bgColor = dark ? '#14171C' : '#FFFFFF';

  const bridgeScript = [
    '(function(){',
    'var host=window.__personaHost;',
    'try{delete window.__personaHost;}catch(_e){}',
    'if(typeof window.__personaHost!=="undefined"){try{window.__personaHost=undefined;}catch(_e2){}}',
    'var nonce=' + safeNonceJson + ';',
    'function send(payload){',
    'if(!host||typeof host.post!=="function"){return false;}',
    'try{host.post(JSON.stringify(payload));return true;}catch(_e3){return false;}',
    '}',
    'var api=Object.freeze({',
    'reply:function(text){return send({instance:nonce,kind:"reply",text:typeof text==="string"?text:String(text==null?"":text)});},',
    'open:function(url){return send({instance:nonce,kind:"open",url:typeof url==="string"?url:String(url==null?"":url)});}',
    '});',
    'try{Object.defineProperty(window,"persona",{value:api,writable:false,configurable:false,enumerable:true});}',
    'catch(_e4){window.persona=api;}',
    '})();'
  ].join('');

  return [
    '<!doctype html>',
    '<html><head><meta charset="utf-8">',
    '<meta name="viewport" content="width=device-width,initial-scale=1">',
    '<meta http-equiv="Content-Security-Policy" content="' + csp + '">',
    '<style>:root{color-scheme:' + colorScheme + ';}html,body{margin:0;padding:8px;box-sizing:border-box;width:100%;overflow-x:hidden;background:' + bgColor +
      ';color:' + textColor + ';font-family:system-ui,-apple-system,sans-serif;}</style>',
    '<script>' + bridgeScript + '</script>',
    '</head><body>',
    html,
    '</body></html>'
  ].join('');
}

export function sameHTMLCardRequest(a: HTMLCardRequest | undefined, b: HTMLCardRequest | undefined): boolean {
  if (!a || !b) return false;
  return a.kind === b.kind && a.text === b.text && a.url === b.url;
}

/** Coordinates confirmation mutex, single-reply lock, and decline muting for an HTML card. */
export class HTMLCardActionState {
  pending: HTMLCardRequest | undefined = undefined;
  sending: boolean = false;
  consumed: boolean = false;
  muted: boolean = false;

  receive(request: HTMLCardRequest, answered: boolean): boolean {
    if (this.muted || this.sending || this.pending !== undefined) return false;
    if (request.kind === 'reply' && (answered || this.consumed)) return false;
    this.pending = request;
    return true;
  }

  approve(request: HTMLCardRequest, answered: boolean): boolean {
    if (!sameHTMLCardRequest(this.pending, request) || this.sending) return false;
    if (request.kind === 'reply' && (answered || this.consumed)) {
      this.pending = undefined;
      return false;
    }
    this.pending = undefined;
    this.sending = true;
    return true;
  }

  complete(request: HTMLCardRequest, success: boolean): void {
    this.sending = false;
    if (request.kind === 'reply' && success) {
      this.consumed = true;
    }
  }

  decline(): void {
    if (this.pending === undefined) return;
    this.pending = undefined;
    this.muted = true;
  }

  dismiss(): void {
    this.pending = undefined;
  }

  restart(): void {
    this.pending = undefined;
    this.muted = false;
  }
}

/** Bounds concurrently active sandboxed HTML WebViews across the app. */
export class HTMLExecutionBudget {
  static readonly shared: HTMLExecutionBudget = new HTMLExecutionBudget(HTML_CARD_MAX_BUDGET);
  static readonly maximum: number = HTML_CARD_MAX_BUDGET;

  readonly maxConcurrent: number;
  private owners: Set<string> = new Set();
  private listeners: Set<() => void> = new Set();

  constructor(maxConcurrent: number = HTML_CARD_MAX_BUDGET) {
    this.maxConcurrent = maxConcurrent > 0 ? maxConcurrent : HTML_CARD_MAX_BUDGET;
  }

  count(): number {
    return this.owners.size;
  }

  has(owner: string): boolean {
    return this.owners.has(owner);
  }

  ownersList(): string[] {
    return Array.from(this.owners);
  }

  acquire(owner: string): boolean {
    if (!owner) return false;
    if (this.owners.has(owner)) return true;
    if (this.owners.size >= this.maxConcurrent) return false;
    this.owners.add(owner);
    this.notify();
    return true;
  }

  release(owner: string): boolean {
    if (!this.owners.delete(owner)) return false;
    this.notify();
    return true;
  }

  subscribe(listener: () => void): () => void {
    this.listeners.add(listener);
    return (): void => {
      this.listeners.delete(listener);
    };
  }

  private notify(): void {
    const snapshot = Array.from(this.listeners);
    for (let i = 0; i < snapshot.length; i++) {
      snapshot[i]();
    }
  }
}
