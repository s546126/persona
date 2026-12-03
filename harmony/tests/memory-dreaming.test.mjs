import test from 'node:test';
import assert from 'node:assert/strict';
import { registerHooks, stripTypeScriptTypes } from 'node:module';
import { readdirSync, readFileSync } from 'node:fs';
import { testFixture } from './support/test-resources.mjs';
import { phoneSettingsSearchCatalog } from '../entry/src/main/ets/core/PhoneSettingsNavigation.ts';
import {
  buildMemoryCardPatch,
  buildMemoryDreamingPayload,
  filterMemoryCards,
  parseMemoryCardsResponse,
  parseMemoryDreamingValue,
  verifyMemoryDreamingEcho
} from '../entry/src/main/ets/core/MemoryDreaming.ts';

registerHooks({
  resolve(specifier, context, next) {
    if (specifier === '@kit.ArkTS') return { url: 'persona-dream:arkts', shortCircuit: true };
    if (specifier === '../platform/HubTransport') return { url: 'persona-dream:transport', shortCircuit: true };
    if (specifier === '../platform/LocalStore') return { url: 'persona-dream:local-store', shortCircuit: true };
    if (specifier === './MutationStore') return { url: 'persona-dream:mutation-store', shortCircuit: true };
    if (context.parentURL?.endsWith('.ets') && specifier.startsWith('../core/')) {
      return { url: new URL(specifier + '.ts', context.parentURL).href, shortCircuit: true };
    }
    if (context.parentURL?.endsWith('.ets') && specifier.startsWith('.')) {
      return { url: new URL(specifier.endsWith('.ets') ? specifier : specifier + '.ets', context.parentURL).href, shortCircuit: true };
    }
    return next(specifier, context);
  },
  load(url, context, next) {
    if (url === 'persona-dream:arkts') {
      return { format: 'module', source: 'export const util = { TextDecoder: { create: () => ({ decodeToString: () => "" }) } };', shortCircuit: true };
    }
    if (url === 'persona-dream:transport') {
      return {
        format: 'module',
        source: `
          export class EndpointConfig {
            constructor(baseUrl, hubId, token, pin, managerId = '') {
              Object.assign(this, { baseUrl, hubId, token, pin, managerId });
            }
          }
          export class HttpFailure extends Error {
            constructor(status, code, resultUnknown = false, resultPending = false) {
              super(code || 'request_failed'); this.status = status; this.code = code;
              this.resultUnknown = resultUnknown; this.resultPending = resultPending;
            }
          }
          export class HubTransport {
            constructor(config) { this.config = config; }
            async request() { throw new Error('transport_unused'); }
            async requestBytes() { throw new Error('transport_unused'); }
            send() { throw new Error('transport_unused'); }
            close() {}
          }
        `,
        shortCircuit: true
      };
    }
    if (url === 'persona-dream:local-store') return { format: 'module', source: 'export class LocalStore {}', shortCircuit: true };
    if (url === 'persona-dream:mutation-store') return { format: 'module', source: 'export class MutationRecord {} export class MutationStore {}', shortCircuit: true };
    if (url.endsWith('.ets')) {
      const source = readFileSync(new URL(url), 'utf8').replace(/@ObservedV2\s*/g, '').replace(/@Trace\s+/g, '');
      return { format: 'module', source: stripTypeScriptTypes(source), shortCircuit: true };
    }
    return next(url, context);
  }
});

const { AdminWorkspace } = await import('../entry/src/main/ets/models/AdminWorkspace.ets');
const { DemoRepository } = await import('../entry/src/main/ets/models/DemoRepository.ets');
const createAdminWorkspace = testFixture(AdminWorkspace, workspace => workspace.hide());

function adminClientFixture(state = {}) {
  const calls = [];
  let generation = 1;
  const client = {
    profile: { id: 'profile', manager: state.manager || 'work' },
    connected: true,
    demo: false,
    features: [],
    machines: [],
    scope() { return 'profile:' + this.profile.manager; },
    connectionGeneration() { return generation; },
    owns(gen, sc) { return this.connected && gen === generation && sc === this.scope(); },
    operationBlocked() { return false; },
    repo() {
      return {
        call: async (path, method = 'GET', body = {}, op = '', admit) => {
          if (method !== 'GET' && admit && !admit()) throw new Error('request_updated');
          const call = { path, method, body: structuredClone(body), op };
          calls.push(call);
          if (state.onCall) return structuredClone(await state.onCall(call));
          return { ok: true };
        }
      };
    },
    async loadView() { return ''; },
    viewRevision() { return 0; },
    async saveView() {}
  };
  return { client, calls, reconnect: () => { generation++; } };
}

test('parseMemoryDreamingValue, buildMemoryDreamingPayload, and verifyMemoryDreamingEcho cover wire edge cases', () => {
  assert.equal(parseMemoryDreamingValue({ manager: 'assistant', memory_dreaming: true }), true);
  assert.equal(parseMemoryDreamingValue({ manager: 'assistant', memory_dreaming: false }), false);
  assert.equal(parseMemoryDreamingValue({ manager: 'assistant' }), undefined);
  assert.equal(parseMemoryDreamingValue({ manager: 'assistant', memory_dreaming: null }), undefined);
  assert.equal(parseMemoryDreamingValue(undefined), undefined);

  for (const flag of [true, false]) {
    const payload = buildMemoryDreamingPayload(flag);
    assert.deepEqual(Object.keys(payload), ['memory_dreaming']);
    assert.equal(payload.memory_dreaming, flag);
  }

  assert.equal(verifyMemoryDreamingEcho({ manager: 'work', memory_dreaming: true }, 'work', true), true);
  assert.equal(verifyMemoryDreamingEcho({ manager: 'other', memory_dreaming: true }, 'work', true), false);
  assert.equal(verifyMemoryDreamingEcho({ manager: 'work', memory_dreaming: false }, 'work', true), false);
  assert.equal(verifyMemoryDreamingEcho({ manager: 'work' }, 'work', true), false);
  assert.equal(verifyMemoryDreamingEcho({ memory_dreaming: true }, '', true), true);
});

test('parseMemoryCardsResponse handles card metadata, YAML frontmatter, MEMORY.md fallback, dreaming.md flag, and sorting', () => {
  const cards = parseMemoryCardsResponse({
    files: [
      {
        name: 'MEMORY.md',
        content: '- [Index Title](legacy-note.md) — Index hook summary\n- [Dreaming Note](dreaming.md) — Preferences',
        updated_at: '2026-12-01T10:00:00Z'
      },
      {
        name: 'legacy-note.md',
        content: '---\ntype: feedback\n---\n\nAlways verify exact counts.',
        updated_at: '2026-11-28T08:00:00Z'
      },
      {
        name: 'alpha.md',
        content: '---\ntitle: "Alpha Note"\ndescription: \'Quoted desc\'\ntype: project\n---\n\nAlpha body.',
        updated_at: '2026-11-29T09:00:00Z'
      },
      {
        name: 'beta.md',
        content: 'Plain note without frontmatter',
        updated_at: '2026-11-29T09:00:00Z'
      },
      {
        name: 'dreaming.md',
        content: '---\ntitle: Dreaming Preferences\ntype: user\n---\n\nKeep diffs small.',
        updated_at: '2026-11-30T12:00:00Z',
        card: {
          title: 'Dreaming Preferences',
          category: 'user',
          description: 'Consolidated from main chat',
          body: 'Keep diffs small.',
          revision: 'rev-dream-1',
          edit_metadata: false
        }
      }
    ]
  });

  assert.deepEqual(cards.map(c => c.name), ['dreaming.md', 'alpha.md', 'beta.md', 'legacy-note.md']);
  assert.equal(cards[0].isDreamingNote, true);
  assert.equal(cards[0].editable, true);
  assert.equal(cards[0].edit_metadata, false);
  assert.equal(cards[1].isDreamingNote, false);
  assert.equal(cards[1].title, 'Alpha Note');
  assert.equal(cards[1].description, 'Quoted desc');
  assert.equal(cards[1].category, 'project');
  assert.equal(cards[3].title, 'Index Title');
  assert.equal(cards[3].description, 'Index hook summary');
  assert.equal(cards[3].category, 'feedback');
  assert.equal(cards[3].editable, false);

  assert.deepEqual(filterMemoryCards(cards, 'user', '').map(c => c.name), ['dreaming.md']);
  assert.deepEqual(filterMemoryCards(cards, 'uncategorized', '').map(c => c.name), ['beta.md']);
  assert.deepEqual(filterMemoryCards(cards, 'all', 'verify exact').map(c => c.name), ['legacy-note.md']);
});

test('buildMemoryCardPatch sends only revision and changed fields', () => {
  const original = { title: 'Release Style', category: 'feedback', body: 'Line 1' };
  assert.equal(buildMemoryCardPatch('rev-1', original, { title: 'Release Style', category: 'feedback', body: 'Line 1' }), undefined);
  assert.equal(buildMemoryCardPatch('', original, { title: 'New', category: 'feedback', body: 'Line 1' }), undefined);
  assert.equal(buildMemoryCardPatch('rev-1', original, { title: '   ', category: 'feedback', body: 'Line 1' }), undefined);

  assert.deepEqual(
    buildMemoryCardPatch('rev-1', original, { title: ' Release Style ', category: 'feedback', body: 'Line 2' }),
    { revision: 'rev-1', body: 'Line 2' }
  );
  assert.deepEqual(
    buildMemoryCardPatch('rev-2', original, { title: 'Updated Title', category: 'project', body: 'Line 1' }),
    { revision: 'rev-2', title: 'Updated Title', category: 'project' }
  );
});

test('AdminWorkspace memory dreaming loads cards, sends single-key PUT, rolls back on mismatch/error, and patches cards', async () => {
  let dreaming = false;
  let cardRev = 'rev-1';
  let cardBody = 'Old body';
  let echoOverride = null;

  const env = adminClientFixture({
    manager: 'work',
    onCall: async (call) => {
      if (call.method === 'GET' && call.path === '/api/v1/assistant/memory?view=cards') {
        return {
          files: [
            { name: 'MEMORY.md', content: '- [Dreaming](dreaming.md)', updated_at: '2026-12-01T00:00:00Z' },
            {
              name: 'dreaming.md',
              content: cardBody,
              updated_at: '2026-12-01T01:00:00Z',
              card: { title: 'Dreaming', category: 'user', description: 'Auto', body: cardBody, revision: cardRev, edit_metadata: false }
            }
          ]
        };
      }
      if (call.method === 'GET' && call.path === '/api/v1/assistant') {
        return { manager: 'work', memory_dreaming: dreaming };
      }
      if (call.method === 'PUT' && call.path === '/api/v1/assistant') {
        assert.deepEqual(call.body, { memory_dreaming: !dreaming });
        if (echoOverride) return echoOverride;
        dreaming = call.body.memory_dreaming;
        return { manager: 'work', memory_dreaming: dreaming };
      }
      if (call.method === 'PATCH' && call.path === '/api/v1/assistant/memory/dreaming.md') {
        assert.deepEqual(call.body, { revision: cardRev, body: 'New body' });
        cardBody = call.body.body;
        cardRev = 'rev-2';
        return {
          name: 'dreaming.md',
          content: cardBody,
          updated_at: '2026-12-01T02:00:00Z',
          card: { title: 'Dreaming', category: 'user', description: 'Auto', body: cardBody, revision: cardRev, edit_metadata: false }
        };
      }
    }
  });

  const ws = createAdminWorkspace();
  await ws.open(env.client, 'memory', true);
  assert.equal(ws.memoryDreamingSupported, true);
  assert.equal(ws.memoryDreaming, false);
  assert.equal(ws.memoryCards.length, 1);
  assert.equal(ws.memoryCards[0].isDreamingNote, true);
  assert.equal(ws.memoryRows.length, 2);

  // Successful optimistic toggle
  assert.equal(await ws.setMemoryDreaming(ws.capture('/api/v1/assistant'), true), true);
  assert.equal(ws.memoryDreaming, true);
  assert.equal(ws.memoryDreamingError, '');

  // Mismatched manager echo rolls back cleanly
  echoOverride = { manager: 'other', memory_dreaming: false };
  assert.equal(await ws.setMemoryDreaming(ws.capture('/api/v1/assistant'), false), false);
  assert.equal(ws.memoryDreaming, true);
  assert.equal(ws.memoryDreamingError, 'memory_dreaming_unconfirmed');

  // Card patch updates revision and refreshes
  echoOverride = null;
  const card = ws.memoryCards[0];
  assert.equal(
    await ws.patchMemoryCard(ws.capture('/api/v1/assistant/memory/dreaming.md'), 'dreaming.md', card, {
      title: card.title,
      category: card.category,
      body: 'New body'
    }),
    true
  );
  assert.equal(ws.memoryCards[0].body, 'New body');
  assert.equal(ws.memoryCards[0].revision, 'rev-2');
});

test('DemoRepository serves memory_dreaming and /api/v1/assistant/memory* CRUD offline', async () => {
  const repo = new DemoRepository();
  const initial = await repo.call('/api/v1/assistant', 'GET');
  assert.equal(initial.memory_dreaming, false);

  const toggled = await repo.call('/api/v1/assistant', 'PUT', { memory_dreaming: true });
  assert.equal(toggled.memory_dreaming, true);

  const cardsRes = await repo.call('/api/v1/assistant/memory?view=cards', 'GET');
  const cards = parseMemoryCardsResponse(cardsRes);
  assert.equal(cards.length, 3);
  assert.equal(cards[0].isDreamingNote, true);

  const patched = await repo.call('/api/v1/assistant/memory/dreaming.md', 'PATCH', {
    revision: cards[0].revision,
    body: 'Updated preference body.'
  });
  assert.equal(patched.card.body, 'Updated preference body.');
  assert.notEqual(patched.card.revision, cards[0].revision);
});

test('memory_dreaming.json has identical keys across all 4 locales and no duplicates across element files', () => {
  const locales = ['base', 'en_US', 'zh_CN', 'ja_JP'];
  const readJson = (loc, file) => JSON.parse(readFileSync(new URL(`../entry/src/main/resources/${loc}/element/${file}`, import.meta.url), 'utf8')).string;
  const baseKeys = readJson('base', 'memory_dreaming.json').map(e => e.name);
  assert.equal(new Set(baseKeys).size, baseKeys.length);

  for (const loc of locales) {
    const entries = readJson(loc, 'memory_dreaming.json');
    const keys = entries.map(e => e.name);
    assert.deepEqual(keys.slice().sort(), baseKeys.slice().sort(), `locale ${loc} key mismatch`);
    for (const e of entries) assert.ok(e.value && e.value.trim().length > 0, `${loc}:${e.name} empty`);

    const allKeys = new Set();
    for (const file of readdirSync(new URL(`../entry/src/main/resources/${loc}/element/`, import.meta.url))) {
      if (!file.endsWith('.json') || file.includes('color') || file === 'float.json') continue;
      const list = readJson(loc, file);
      if (!Array.isArray(list)) continue;
      for (const item of list) {
        assert.equal(allKeys.has(item.name), false, `duplicate key ${item.name} in ${loc}/${file}`);
        allKeys.add(item.name);
      }
    }
  }
});

test('MemoryDreamingCard, AdminWorkspacePage, KnowledgeWorkspacePage, and Index preserve required testIds and callbacks', () => {
  const card = readFileSync(new URL('../entry/src/main/ets/components/MemoryDreamingCard.ets', import.meta.url), 'utf8');
  const adminPage = readFileSync(new URL('../entry/src/main/ets/components/AdminWorkspacePage.ets', import.meta.url), 'utf8');
  const kbPage = readFileSync(new URL('../entry/src/main/ets/components/KnowledgeWorkspacePage.ets', import.meta.url), 'utf8');
  const index = readFileSync(new URL('../entry/src/main/ets/pages/Index.ets', import.meta.url), 'utf8');

  assert.match(card, /id\('assistant\.memory\.dreaming'\)/);
  assert.match(card, /PersonaStatusPill\(/);
  assert.match(card, /id\('assistant\.memory\.dreaming\.error'\)/);
  assert.match(card, /tr\('memory_dreaming_footer'\)/);

  assert.match(adminPage, /@Event onOpenPage:/);
  assert.match(adminPage, /id\('admin\.assistant\.open_memory'\)/);
  assert.match(adminPage, /MemoryDreamingCard\(/);
  assert.match(adminPage, /id\('admin\.memory\.file'\)/);
  assert.match(adminPage, /id\('admin\.memory\.content'\)/);
  assert.match(adminPage, /id\('admin\.memory\.save'\)/);
  assert.match(adminPage, /id\('admin\.memory\.delete'\)/);

  assert.match(kbPage, /@Event onOpenMemory:/);
  assert.match(kbPage, /id\('knowledge\.open_memory'\)/);

  assert.match(index, /onOpenMemory:/);
  assert.match(index, /onOpenPage:/);
});

test('SettingsDirectory search returns memory and urgent_calls without duplicate entries', () => {
  const directory = readFileSync(new URL('../entry/src/main/ets/components/SettingsDirectory.ets', import.meta.url), 'utf8');
  const catalog = directory.slice(directory.indexOf('const AGENT_OPTIONS:'), directory.indexOf('function languageName('));
  const labels = directory.slice(directory.indexOf('function settingLabel('), directory.indexOf('@ComponentV2'));
  const appear = directory.slice(directory.indexOf('  aboutToAppear():'), directory.indexOf('  aboutToDisappear():'));
  const lookup = directory.slice(directory.indexOf('  @Computed get results()'), directory.indexOf('  @Builder managerMenu('))
    .replace('@Computed ', '');

  const loadStrings = (file) => JSON.parse(readFileSync(new URL(`../entry/src/main/resources/zh_CN/element/${file}`, import.meta.url), 'utf8')).string;
  const strings = new Map([
    ...loadStrings('string.json').map(e => [e.name, e.value]),
    ...loadStrings('memory_dreaming.json').map(e => [e.name, e.value]),
    ...loadStrings('urgent_triage.json').map(e => [e.name, e.value])
  ]);

  const Search = new Function(
    'tr', 'phoneSettingsSearchCatalog', 'canIUse',
    stripTypeScriptTypes(catalog + labels + ' class Search {' + appear + lookup + '}') + ';return Search'
  )(key => strings.get(key) || key, phoneSettingsSearchCatalog, () => true);

  const page = new Search();
  Object.assign(page, {
    initialQuery: '',
    label: id => (id === 'memory' ? 'admin_memory' : id),
    subtitle: () => '',
    meeting: { open() {} },
    readHubStatus() {},
    field: { stopEditing() {} },
    onOpen: () => {}
  });
  page.aboutToAppear();

  for (const q of ['memory', '记忆', '记忆 偏好']) {
    page.query = q;
    const hits = page.results.filter(id => id === 'memory');
    assert.equal(hits.length, 1, `expected single memory hit for query "${q}", got ${JSON.stringify(page.results)}`);
  }

  page.query = '加急来电';
  assert.deepEqual(page.results.filter(id => id === 'urgent_calls'), ['urgent_calls']);
});
