const BASE64_ALPHABET: string = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/';

function encodeBase64(bytes: Uint8Array): string {
  let out = '';
  for (let i = 0; i < bytes.length; i += 3) {
    const b0 = bytes[i];
    const has1 = i + 1 < bytes.length;
    const has2 = i + 2 < bytes.length;
    const b1 = has1 ? bytes[i + 1] : 0;
    const b2 = has2 ? bytes[i + 2] : 0;
    const triplet = (b0 << 16) | (b1 << 8) | b2;
    out += BASE64_ALPHABET[(triplet >> 18) & 0x3f];
    out += BASE64_ALPHABET[(triplet >> 12) & 0x3f];
    out += has1 ? BASE64_ALPHABET[(triplet >> 6) & 0x3f] : '=';
    out += has2 ? BASE64_ALPHABET[triplet & 0x3f] : '=';
  }
  return out;
}

function writeUint32BE(buf: Uint8Array, offset: number, value: number): void {
  buf[offset] = (value >>> 24) & 0xff;
  buf[offset + 1] = (value >>> 16) & 0xff;
  buf[offset + 2] = (value >>> 8) & 0xff;
  buf[offset + 3] = value & 0xff;
}

function writeUint16LE(buf: Uint8Array, offset: number, value: number): void {
  buf[offset] = value & 0xff;
  buf[offset + 1] = (value >>> 8) & 0xff;
}

function writeUint32LE(buf: Uint8Array, offset: number, value: number): void {
  buf[offset] = value & 0xff;
  buf[offset + 1] = (value >>> 8) & 0xff;
  buf[offset + 2] = (value >>> 16) & 0xff;
  buf[offset + 3] = (value >>> 24) & 0xff;
}

function crc32(bytes: Uint8Array, start: number, length: number): number {
  let crc = 0xffffffff;
  for (let i = 0; i < length; i++) {
    crc ^= bytes[start + i];
    for (let bit = 0; bit < 8; bit++) {
      const mask = -(crc & 1);
      crc = (crc >>> 1) ^ (0xedb88320 & mask);
    }
  }
  return (crc ^ 0xffffffff) >>> 0;
}

function adler32(bytes: Uint8Array): number {
  let s1 = 1;
  let s2 = 0;
  const mod = 65521;
  for (let i = 0; i < bytes.length; i++) {
    s1 = (s1 + bytes[i]) % mod;
    s2 = (s2 + s1) % mod;
  }
  return ((s2 << 16) | s1) >>> 0;
}

function makePngChunk(type: string, data: Uint8Array): Uint8Array {
  const chunk = new Uint8Array(12 + data.length);
  writeUint32BE(chunk, 0, data.length);
  for (let i = 0; i < 4; i++) {
    chunk[4 + i] = type.charCodeAt(i);
  }
  chunk.set(data, 8);
  const checksum = crc32(chunk, 4, 4 + data.length);
  writeUint32BE(chunk, 8 + data.length, checksum);
  return chunk;
}

/** Synthesizes a valid 16-bit mono 8 kHz PCM WAV chime. */
export function buildDemoWavBytes(): Uint8Array {
  const sampleRate = 8000;
  const numSamples = 4000;
  const dataSize = numSamples * 2;
  const bytes = new Uint8Array(44 + dataSize);

  const riff = 'RIFF';
  const wave = 'WAVE';
  const fmt = 'fmt ';
  const dataTag = 'data';
  for (let i = 0; i < 4; i++) {
    bytes[i] = riff.charCodeAt(i);
    bytes[8 + i] = wave.charCodeAt(i);
    bytes[12 + i] = fmt.charCodeAt(i);
    bytes[36 + i] = dataTag.charCodeAt(i);
  }
  writeUint32LE(bytes, 4, 36 + dataSize);
  writeUint32LE(bytes, 16, 16);
  writeUint16LE(bytes, 20, 1);
  writeUint16LE(bytes, 22, 1);
  writeUint32LE(bytes, 24, sampleRate);
  writeUint32LE(bytes, 28, sampleRate * 2);
  writeUint16LE(bytes, 32, 2);
  writeUint16LE(bytes, 34, 16);
  writeUint32LE(bytes, 40, dataSize);

  for (let i = 0; i < numSamples; i++) {
    const t = i / sampleRate;
    const freq = t < 0.25 ? 523.25 : 659.25;
    const localT = t < 0.25 ? t : t - 0.25;
    const env = Math.min(1, localT / 0.015) * Math.exp(-localT * 9.0);
    const sample = Math.round(Math.sin(2 * Math.PI * freq * t) * 11000 * env);
    writeUint16LE(bytes, 44 + i * 2, sample < 0 ? sample + 0x10000 : sample);
  }
  return bytes;
}

/** Synthesizes a valid 192x128 RGBA PNG preview card graphic. */
export function buildDemoPngBytes(): Uint8Array {
  const width = 192;
  const height = 128;
  const stride = 1 + width * 4;
  const raw = new Uint8Array(height * stride);

  for (let y = 0; y < height; y++) {
    const rowOffset = y * stride;
    raw[rowOffset] = 0;
    for (let x = 0; x < width; x++) {
      const px = rowOffset + 1 + x * 4;
      const inBar = y >= 28 && y <= 100 && x >= 24 && x <= 168;
      const barCol = Math.floor((x - 24) / 48);
      let r = 24 + Math.round((x / width) * 32);
      let g = 34 + Math.round((y / height) * 44);
      let b = 58 + Math.round((x / width) * 64);
      if (inBar) {
        if (barCol === 0 && y >= 56) { r = 56; g = 189; b = 248; }
        else if (barCol === 1 && y >= 38) { r = 34; g = 197; b = 94; }
        else if (barCol === 2 && y >= 68) { r = 250; g = 204; b = 21; }
      }
      raw[px] = r;
      raw[px + 1] = g;
      raw[px + 2] = b;
      raw[px + 3] = 255;
    }
  }

  const maxBlock = 65535;
  const blocks: Uint8Array[] = [];
  for (let offset = 0; offset < raw.length; offset += maxBlock) {
    const len = Math.min(maxBlock, raw.length - offset);
    const isFinal = offset + len >= raw.length ? 1 : 0;
    const block = new Uint8Array(5 + len);
    block[0] = isFinal;
    writeUint16LE(block, 1, len);
    writeUint16LE(block, 3, (~len) & 0xffff);
    block.set(raw.subarray(offset, offset + len), 5);
    blocks.push(block);
  }

  let zlibLen = 2 + 4;
  for (let i = 0; i < blocks.length; i++) zlibLen += blocks[i].length;
  const zlib = new Uint8Array(zlibLen);
  zlib[0] = 0x78;
  zlib[1] = 0x01;
  let pos = 2;
  for (let i = 0; i < blocks.length; i++) {
    zlib.set(blocks[i], pos);
    pos += blocks[i].length;
  }
  writeUint32BE(zlib, pos, adler32(raw));

  const ihdrData = new Uint8Array(13);
  writeUint32BE(ihdrData, 0, width);
  writeUint32BE(ihdrData, 4, height);
  ihdrData[8] = 8;
  ihdrData[9] = 6;
  ihdrData[10] = 0;
  ihdrData[11] = 0;
  ihdrData[12] = 0;

  const signature = new Uint8Array([137, 80, 78, 71, 13, 10, 26, 10]);
  const ihdr = makePngChunk('IHDR', ihdrData);
  const idat = makePngChunk('IDAT', zlib);
  const iend = makePngChunk('IEND', new Uint8Array(0));

  const out = new Uint8Array(signature.length + ihdr.length + idat.length + iend.length);
  let outPos = 0;
  out.set(signature, outPos); outPos += signature.length;
  out.set(ihdr, outPos); outPos += ihdr.length;
  out.set(idat, outPos); outPos += idat.length;
  out.set(iend, outPos);
  return out;
}

export const DEMO_WAV_BASE64: string = encodeBase64(buildDemoWavBytes());
export const DEMO_PNG_BASE64: string = encodeBase64(buildDemoPngBytes());

export const DEMO_METRICS_CSV: string = [
  'service,region,p50_ms,p95_ms,error_rate,status',
  'api-gateway,cn-east-1,14.2,38.6,0.02%,healthy',
  'session-relay,cn-east-1,21.5,54.1,0.05%,healthy',
  'file-streamer,cn-north-1,18.9,49.0,0.01%,healthy',
  'view-bridge,us-west-2,27.4,71.3,0.14%,watch',
  'audit-worker,eu-central-1,9.8,24.7,0.00%,healthy'
].join('\n') + '\n';

export const DEMO_BENCHMARKS_TSV: string = [
  'suite\tcases\tduration_ms\tmemory_mb\tresult',
  'assistant-view\t23\t42\t18.4\tpass',
  'rich-files\t16\t29\t22.1\tpass',
  'html-sandbox\t14\t31\t16.0\tpass',
  'core-replay\t39\t68\t24.8\tpass'
].join('\n') + '\n';

export const DEMO_NOTEBOOK_IPYNB: string = JSON.stringify({
  nbformat: 4,
  nbformat_minor: 5,
  metadata: {
    kernelspec: { name: 'python3', display_name: 'Python 3', language: 'python' },
    language_info: { name: 'python' }
  },
  cells: [
    {
      cell_type: 'markdown',
      source: ['# Release v2.4 Readiness\n', '\n', 'Latency and test suite summary across Harmony & Hub targets.']
    },
    {
      cell_type: 'code',
      execution_count: 1,
      source: [
        'import statistics\n',
        'latencies = [14.2, 21.5, 18.9, 27.4, 9.8]\n',
        'print(f"median={statistics.median(latencies):.1f}ms max={max(latencies):.1f}ms")'
      ],
      outputs: [
        {
          output_type: 'stream',
          name: 'stdout',
          text: ['median=18.9ms max=27.4ms\n']
        },
        {
          output_type: 'execute_result',
          execution_count: 1,
          data: {
            'text/html': '<table><thead><tr><th>Metric</th><th>Value</th></tr></thead><tbody><tr><td>Suites Passing</td><td>42 / 42</td></tr><tr><td>P95 Latency</td><td>71.3 ms</td></tr></tbody></table>',
            'text/plain': 'Suites Passing: 42/42, P95 Latency: 71.3 ms'
          }
        },
        {
          output_type: 'display_data',
          data: {
            'image/png': DEMO_PNG_BASE64,
            'text/plain': '<Figure 192x128>'
          }
        }
      ]
    },
    {
      cell_type: 'code',
      execution_count: 2,
      source: ['verify_release_gate(strict=True)'],
      outputs: [
        {
          output_type: 'error',
          ename: 'GateWarning',
          evalue: 'watch status on view-bridge',
          traceback: ['\u001b[31mGateWarning\u001b[0m: view-bridge p95=71.3ms exceeds 65ms target']
        }
      ]
    }
  ]
}, null, 2);

export const DEMO_REPORT_CSS: string = [
  'body { font-family: system-ui, sans-serif; padding: 16px; line-height: 1.5; }',
  '.card { border: 1px solid rgba(128,128,128,0.28); border-radius: 12px; padding: 14px; margin-bottom: 12px; }',
  '.badge { display: inline-block; padding: 2px 8px; border-radius: 999px; font-size: 12px; background: rgba(34,197,94,0.16); }'
].join('\n');

export const DEMO_DIAGRAM_SVG: string = [
  '<svg xmlns="http://www.w3.org/2000/svg" width="240" height="80" viewBox="0 0 240 80">',
  '<rect x="2" y="2" width="236" height="76" rx="12" fill="#0f172a" stroke="#38bdf8" stroke-width="2"/>',
  '<text x="120" y="45" text-anchor="middle" fill="#e2e8f0" font-family="sans-serif" font-size="14">ReleaseDesk v2.4</text>',
  '</svg>'
].join('');

export const DEMO_REPORT_HTML: string = [
  '<!doctype html>',
  '<html><head><meta charset="utf-8"><title>ReleaseDesk Report</title>',
  '<link rel="stylesheet" href="report.css">',
  '</head><body>',
  '<div class="card"><h2>ReleaseDesk v2.4 Report <span class="badge">Green</span></h2>',
  '<p>All host verification suites passed with zero regressions.</p>',
  '<img src="diagram.svg" alt="ReleaseDesk diagram" style="max-width:100%;height:auto">',
  '<p><a href="https://example.com/releasedesk/v2.4">Open release notes</a></p></div>',
  '</body></html>'
].join('\n');

export const DEMO_HTML_VIEW_INNER_HTML: string = [
  '<div style="font-family:system-ui,sans-serif;display:flex;flex-direction:column;gap:8px;width:100%;box-sizing:border-box">',
  '<div style="font-weight:600;font-size:14px">Release Candidate Scorecard</div>',
  '<div style="display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:6px">',
  '<div style="padding:6px;border-radius:8px;background:rgba(56,189,248,0.14);font-size:12px"><div>Option A</div><strong>62 pts</strong></div>',
  '<div style="padding:6px;border-radius:8px;background:rgba(34,197,94,0.18);font-size:12px"><div>Option B</div><strong>88 pts</strong></div>',
  '<div style="padding:6px;border-radius:8px;background:rgba(250,204,21,0.16);font-size:12px"><div>Option C</div><strong>45 pts</strong></div>',
  '</div>',
  '<div style="display:flex;gap:8px;flex-wrap:wrap">',
  '<button id="approve-b" onclick="window.persona && window.persona.reply(\'Approve Option B for v2.4\')" ',
  'style="padding:7px 11px;border-radius:8px;border:none;background:#2563eb;color:#fff;font-size:12px;font-weight:600;cursor:pointer">Approve Option B</button>',
  '<button id="open-notes" onclick="window.persona && window.persona.open(\'https://example.com/release-notes\')" ',
  'style="padding:7px 11px;border-radius:8px;border:1px solid rgba(128,128,128,0.4);background:transparent;color:inherit;font-size:12px;cursor:pointer">Open Release Notes</button>',
  '</div></div>'
].join('');

export const DEMO_HTML_VIEW_BLOCK: Record<string, Object> = {
  title: 'Release Scorecard',
  fallback: 'Option A: 62 pts · Option B: 88 pts (Recommended) · Option C: 45 pts.',
  sections: [
    {
      items: [
        {
          type: 'html',
          key: 'release_scorecard',
          title: 'Interactive Scorecard',
          height: 220,
          html: DEMO_HTML_VIEW_INNER_HTML
        }
      ]
    }
  ]
};
