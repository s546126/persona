import { EndpointConfig, HttpFailure } from '../platform/HubTransport';
import { LocalStore } from '../platform/LocalStore';
import { ChatMessage, ResourceRow, Wire } from './Wire';
import { HubRepository } from './HubRepository';
import { DemoTransport } from './DemoTransport';
import {
  DEMO_BENCHMARKS_TSV,
  DEMO_DIAGRAM_SVG,
  DEMO_HTML_VIEW_BLOCK,
  DEMO_METRICS_CSV,
  DEMO_NOTEBOOK_IPYNB,
  DEMO_PNG_BASE64,
  DEMO_REPORT_CSS,
  DEMO_REPORT_HTML,
  DEMO_WAV_BASE64
} from '../core/DemoRichMediaFixtures';

function demoValidSpaceSlug(slug: string): boolean {
  if (!slug || slug.length < 2 || slug.length > 32) return false;
  if (!/^[a-z][a-z0-9-]{1,31}$/.test(slug)) return false;
  return !['main', 'health', 'assistant', 'guest', 'spaces', 'tracks'].includes(slug);
}

function demoManagedBlocks(content: string): string[] {
  const blocks: string[] = [];
  const head = '<!-- persona:managed:';
  const tail = ':begin -->';
  let search = 0;
  while (true) {
    const begin = content.indexOf(head, search);
    if (begin < 0) break;
    let i = begin + head.length;
    while (i < content.length && /[a-z0-9_-]/.test(content.charAt(i))) i++;
    if (i <= begin + head.length || !content.startsWith(tail, i)) {
      search = begin + 1;
      continue;
    }
    const name = content.slice(begin + head.length, i);
    const endMarker = '<!-- persona:managed:' + name + ':end -->';
    const endAt = content.indexOf(endMarker, i + tail.length);
    const stop = endAt >= 0 ? endAt + endMarker.length : content.length;
    blocks.push(content.slice(begin, stop));
    search = stop;
  }
  return blocks;
}

function demoSameManagedBlocks(before: string, after: string): boolean {
  const a = demoManagedBlocks(before);
  const b = demoManagedBlocks(after);
  return a.length === b.length && a.every((v: string, idx: number) => v === b[idx]);
}

function demoValidApprovalPhrases(phrases: string[]): boolean {
  if (phrases.length > 8) return false;
  const seen = new Set<string>();
  for (const phrase of phrases) {
    if (!phrase || phrase.trim() !== phrase || Array.from(phrase).length > 32 || seen.has(phrase)) return false;
    seen.add(phrase);
  }
  return true;
}

type DemoRecord = Record<string, Object>;

function demoRecord(keys: string[], values: Object[]): DemoRecord { return Wire.payload(keys, values); }

function omitFields(source: DemoRecord, excluded: string[]): DemoRecord {
  const keys: string[] = [], values: Object[] = [];
  Object.keys(source).forEach((key: string) => {
    if (!excluded.includes(key)) { keys.push(key); values.push(source[key]); }
  });
  return Wire.payload(keys, values);
}

const DEMO_HUB: string = 'demo';
const DEMO_MANAGER: string = 'demo';
const DEMO_MACHINE: string = 'demo-mac';
const DEMO_BASE_URL: string = 'http://127.0.0.1:1/';
const DEMO_LARK_ACCOUNT: string = 'demo-lark-account';
const DEMO_LARK_CONVERSATION: string = 'demo-lark-room';
const DEMO_MAIL_ACCOUNT: string = 'demo-mail-account';
const MAX_TEXT_BYTES: number = 100000;
const MAX_BODY_BYTES: number = 256 * 1024;
const MAX_RESPONSE_BYTES: number = 4 * 1024 * 1024;
const MAX_TRANSCRIPT_ITEMS: number = 80;
const MAX_DATA_ROWS: number = 256;
const MAX_CACHED_OPERATIONS: number = 128;

interface DemoPath {
  parts: string[];
  query: Record<string, string>;
}

/** A synchronous roster for the demo entry screen; every call returns detached rows. */
export class DemoRoster {
  features: string[] = [];
  mainId: string = '';
  leaders: string[] = [];
  machines: ResourceRow[] = [];
  sessions: ResourceRow[] = [];
  conversations: ResourceRow[] = [];
  todos: ResourceRow[] = [];
  knowledge: ResourceRow[] = [];
  inbox: ResourceRow[] = [];
}

function utf8Bytes(value: string): number {
  let bytes = 0;
  for (let index = 0; index < value.length; index++) {
    const code = value.charCodeAt(index);
    if (code <= 0x7f) bytes++;
    else if (code <= 0x7ff) bytes += 2;
    else if (code >= 0xd800 && code <= 0xdbff && index + 1 < value.length) {
      const next = value.charCodeAt(index + 1);
      if (next >= 0xdc00 && next <= 0xdfff) { bytes += 4; index++; }
      else bytes += 3;
    } else bytes += 3;
  }
  return bytes;
}

function cloneRecord(value: DemoRecord): DemoRecord {
  const encoded = JSON.stringify(value);
  if (!encoded || utf8Bytes(encoded) > MAX_RESPONSE_BYTES) throw new HttpFailure(413, 'demo_payload_too_large');
  return Wire.record(JSON.parse(encoded) as Object);
}

function cloneRecords(values: DemoRecord[]): DemoRecord[] { return values.map((value: DemoRecord) => cloneRecord(value)); }

function nonEmpty(value: string, limit: number = 500): string {
  const trimmed = value.trim();
  if (!trimmed || utf8Bytes(trimmed) > limit) throw new HttpFailure(400, 'demo_invalid_input');
  return trimmed;
}

function textWithin(value: string, limit: number): string {
  if (utf8Bytes(value) > limit) throw new HttpFailure(413, 'demo_text_too_large');
  return value;
}

function safePath(value: string): boolean {
  if (!value || value.length > 512 || !value.startsWith('/demo/')) return false;
  if (/[\\\r\n\u0000-\u001f]/.test(value)) return false;
  return value.split('/').slice(1).every((part: string) => !!part && part !== '.' && part !== '..');
}

function queryDecode(value: string): string {
  try { return decodeURIComponent(value.replace(/\+/g, ' ')); }
  catch (_) { throw new HttpFailure(400, 'demo_invalid_path'); }
}

function parsePath(path: string): DemoPath {
  if (!path || path.length > 8192 || !path.startsWith('/api/v1/') || path.startsWith('//') || path.includes('#') ||
    /[\\\r\n\u0000-\u001f]/.test(path)) throw new HttpFailure(400, 'demo_invalid_path');
  const queryAt = path.indexOf('?'), pathname = queryAt < 0 ? path : path.slice(0, queryAt);
  const parts = pathname.split('/').slice(3);
  if (!parts.length || parts.some((part: string) => !part)) throw new HttpFailure(400, 'demo_invalid_path');
  const decoded = parts.map((part: string, index: number): string => {
    let value = '';
    try { value = decodeURIComponent(part); } catch (_) { throw new HttpFailure(400, 'demo_invalid_path'); }
    const allowViewSlash = index === 4 && parts[0] === 'assistant' && parts[1] === 'conversations' && parts[3] === 'views' &&
      value.split('/').every((sub: string) => !!sub && sub !== '.' && sub !== '..');
    if (!value || value === '.' || value === '..' || (!allowViewSlash && value.includes('/')) || value.includes('\\') || /[\u0000-\u001f]/.test(value))
      throw new HttpFailure(400, 'demo_invalid_path');
    return value;
  });
  const query: Record<string, string> = {};
  if (queryAt >= 0 && queryAt < path.length - 1) {
    for (const component of path.slice(queryAt + 1).split('&')) {
      if (!component) continue;
      const equals = component.indexOf('='), key = queryDecode(equals < 0 ? component : component.slice(0, equals));
      const value = queryDecode(equals < 0 ? '' : component.slice(equals + 1));
      if (!key || Object.keys(query).includes(key)) throw new HttpFailure(400, 'demo_invalid_path');
      query[key] = value;
    }
  }
  return { parts: decoded, query: query };
}

function rowFrom(data: DemoRecord, kind: string): ResourceRow {
  const row = ResourceRow.from(cloneRecord(data), kind);
  row.manager = Wire.text(data, 'manager', DEMO_MANAGER);
  return row;
}

function copyRows(data: DemoRecord[], kind: string): ResourceRow[] { return data.map((item: DemoRecord) => rowFrom(item, kind)); }

function lower(value: string): string { return value.toLowerCase(); }

export interface DemoTranscriptMeta {
  history: string;
  tailBranches: DemoRecord[];
}

/** A synchronous roster for the demo entry screen; every call returns detached rows. */
export class DemoRepository extends HubRepository {
  readonly features: string[] = [
    'managers',
    'messaging',
    'starred_messages',
    'assistant_search',
    'conversation_origin',
    'agent_autoname',
    'conversation_topics',
    'assistant_views',
    'assistant_html_bridge',
    'file_download',
    'builtin_presets',
    'launcher_scope'
  ];
  private sessionsData: DemoRecord[] = [];
  private conversationsData: DemoRecord[] = [];
  private todosData: DemoRecord[] = [];
  private knowledgeData: DemoRecord[] = [];
  private inboxData: DemoRecord[] = [];
  private mailData: DemoRecord[] = [];
  private larkMessages: DemoRecord[] = [];
  private connectorThreads: Map<string, DemoRecord> = new Map();
  private fileModes: Map<string, number> = new Map();
  private starredData: DemoRecord[] = [];
  private standingRevision: number = 0;
  private standingData: DemoRecord[] = [];
  private alwaysGrantsByConversation: Map<string, DemoRecord[]> = new Map();
  private leaderIds: string[] = [];
  private transcripts: Map<string, DemoRecord[]> = new Map();
  private pinsData: DemoRecord = {};
  private mutesData: DemoRecord = {};
  private defaultChatPermission:string='default';
  private inboxModelBinding:DemoRecord={};
  private inboxModelRevision:number=0;
  private interactionsData: DemoRecord[] = [];
  private todoDecisionsData: Map<string, DemoRecord[]> = new Map();
  private nextSuggestionsEnabled: boolean = true;
  private settledRuleSuggestions: Set<string> = new Set();
  private tracksData: DemoRecord[] = [];
  private trackKindsData: DemoRecord[] = [];
  private spaceMds: Map<string, DemoRecord> = new Map();
  private directionsData: DemoRecord[] = [];
  private lnModeEnabled: boolean = true;
  private pushInterceptsData: DemoRecord[] = [];
  private ownerReplyApproval: boolean = false;
  private persistentOwnerActionCards: boolean = false;
  private ownerReplyApprovalPhrases: string[] = ['发', '同意'];
  private memoryDreamingEnabled: boolean = false;
  private memoryFilesData: DemoRecord[] = [];
  private memoryCardSeq: number = 0;
  private urgentCallSettingsData: DemoRecord = {};
  private triageSwitchesData: DemoRecord = {};
  private conversationTopicsData: Map<string, DemoRecord> = new Map();
  private keepSeenUnreadEnabled: boolean = false;
  private spaceCloseUndoArchive: Map<string, string[]> = new Map();
  private transcriptHistory: Map<string, string> = new Map();
  private demoTailBranches: Map<string, DemoRecord[]> = new Map();
  private demoBranches: Map<string, DemoRecord> = new Map();
  private demoGroupVersions: Map<string, DemoRecord[]> = new Map();
  private pendingEditGroups: Map<string, DemoRecord> = new Map();
  private modelProfilesRevision: number = 1;
  private activeModelProfileId: string = 'performance';
  private modelProfilesData: DemoRecord[] = [];
  private modelProfileRollbacks: DemoRecord[] = [];
  private modelProfileEvents: DemoRecord[] = [];
  private livePurposeBindings: Map<string, DemoRecord> = new Map();
  private liveLauncherModels: Map<string, DemoRecord> = new Map();
  private launchersData: DemoRecord[] = [];
  private launcherPresetsData: DemoRecord[] = [];
  private launcherSyncData: DemoRecord[] = [];
  private launcherSecretFlags: Map<string, DemoRecord> = new Map();
  private operationResults: Map<string, DemoRecord> = new Map();
  private operationOrder: string[] = [];
  private demoViewActions: Map<string, DemoRecord> = new Map();
  private demoMainHtmlItemId: string = '';
  private demoMainHtmlBlockKey: string = '';
  private counter: number = 0;
  private messageSequence: number = 0;
  readonly mainId: string = 'demo-main';

  constructor(_local?: LocalStore) {
    // Do not give HubRepository the app database: local demo mutations have no remote receipt/journal.
    super(new EndpointConfig(DEMO_BASE_URL, DEMO_HUB, '', '', DEMO_MANAGER), undefined, () => {}, DEMO_MANAGER,
      new DemoTransport(new EndpointConfig(DEMO_BASE_URL, DEMO_HUB, '', '', DEMO_MANAGER)));
    this.reset();
  }

  /** Reset only the synthetic in-memory world; no user or real-Hub storage is touched. */
  reset(): void {
    this.defaultChatPermission='default';this.inboxModelBinding={};this.inboxModelRevision=0;
    this.nextSuggestionsEnabled = true; this.settledRuleSuggestions = new Set(); this.todoDecisionsData = new Map();
    this.memoryDreamingEnabled = false; this.memoryCardSeq = 1;
    this.memoryFilesData = [
      demoRecord(['name', 'content', 'updated_at'], [
        'MEMORY.md',
        '# Memory\n\n- [User preferences and corrections](dreaming.md) — Auto-consolidated preferences from recent main chats\n- [Release communication style](release-style.md) — Keep release notes concise and verification-first\n- [HarmonyOS client architecture](project-harmony.md) — Pure TS core modules and ArkTS V2 views\n',
        '2026-11-27T08:30:00Z'
      ]),
      demoRecord(['name', 'content', 'updated_at', 'card'], [
        'dreaming.md',
        '---\ntitle: Consolidated Preferences\ntype: user\ndescription: Auto-consolidated preferences from recent main chats\n---\n\n- Prefer direct diffs and exact test counts over high-level summaries.\n- Keep HarmonyOS UI compatible with compact 360vp slabs and wide foldables.\n',
        '2026-11-27T08:30:00Z',
        demoRecord(['title', 'category', 'description', 'body', 'revision', 'edit_metadata'], [
          'Consolidated Preferences',
          'user',
          'Auto-consolidated preferences from recent main chats',
          '- Prefer direct diffs and exact test counts over high-level summaries.\n- Keep HarmonyOS UI compatible with compact 360vp slabs and wide foldables.',
          'demo-mem-rev-dreaming-1',
          false
        ])
      ]),
      demoRecord(['name', 'content', 'updated_at', 'card'], [
        'release-style.md',
        '---\ntitle: Release Communication Style\ntype: feedback\ndescription: Keep release notes concise and verification-first\n---\n\nReport exact command counts, commit SHA, and PR number without extrapolation.\n',
        '2026-11-26T18:10:00Z',
        demoRecord(['title', 'category', 'description', 'body', 'revision', 'edit_metadata'], [
          'Release Communication Style',
          'feedback',
          'Keep release notes concise and verification-first',
          'Report exact command counts, commit SHA, and PR number without extrapolation.',
          'demo-mem-rev-release-1',
          true
        ])
      ]),
      demoRecord(['name', 'content', 'updated_at', 'card'], [
        'project-harmony.md',
        '---\ntitle: HarmonyOS Client Architecture\ntype: project\ndescription: Pure TS core modules and ArkTS V2 views\n---\n\nKeep domain parsers in pure TypeScript under core/ so Node host tests run without ArkUI stubs.\n',
        '2026-11-25T15:00:00Z',
        demoRecord(['title', 'category', 'description', 'body', 'revision', 'edit_metadata'], [
          'HarmonyOS Client Architecture',
          'project',
          'Pure TS core modules and ArkTS V2 views',
          'Keep domain parsers in pure TypeScript under core/ so Node host tests run without ArkUI stubs.',
          'demo-mem-rev-harmony-1',
          true
        ])
      ])
    ];
    this.urgentCallSettingsData = demoRecord(
      ['enabled', 'rules', 'daily_cap', 'quiet', 'retry_minutes', 'ring_computers'],
      [
        false,
        [
          demoRecord(['id', 'builtin'], ['money_loss', true]),
          demoRecord(['id', 'builtin'], ['harm', true]),
          demoRecord(['id', 'builtin'], ['agent_disaster', true])
        ],
        3,
        Wire.parse('{"v":null}')['v'],
        3,
        true
      ]
    );
    this.triageSwitchesData = demoRecord(
      ['enabled', 'decide', 'auto_continue', 'wake', 'reply_reminder', 'reply_reminder_minutes', 'closeout', 'closeout_ask'],
      [false, false, false, false, true, 30, false, false]
    );
    this.conversationTopicsData = new Map(); this.keepSeenUnreadEnabled = false; this.spaceCloseUndoArchive = new Map();
    this.transcriptHistory = new Map(); this.demoTailBranches = new Map(); this.demoBranches = new Map();
    this.demoGroupVersions = new Map(); this.pendingEditGroups = new Map();
    this.resetModelProfilesAndLaunchers();
    this.counter = 0; this.messageSequence = 0; this.transcripts = new Map(); this.operationResults = new Map(); this.operationOrder = [];
    this.demoViewActions = new Map(); this.demoMainHtmlItemId = ''; this.demoMainHtmlBlockKey = '';
    this.connectorThreads = new Map(); this.fileModes = new Map();
    this.fileModes.set('/demo/ReleaseDesk', 0o755);
    this.fileModes.set('/demo/ReleaseDesk/src', 0o755);
    this.fileModes.set('/demo/ReleaseDesk/tests', 0o755);
    this.fileModes.set('/demo/ReleaseDesk/CHANGELOG.md', 0o644);
    this.fileModes.set('/demo/ReleaseDesk/README.md', 0o644);
    this.fileModes.set('/demo/ReleaseDesk/package.json', 0o644);
    this.fileModes.set('/demo/ReleaseDesk/metrics.csv', 0o644);
    this.fileModes.set('/demo/ReleaseDesk/benchmarks.tsv', 0o644);
    this.fileModes.set('/demo/ReleaseDesk/release-analysis.ipynb', 0o644);
    this.fileModes.set('/demo/ReleaseDesk/release-report.html', 0o644);
    this.fileModes.set('/demo/ReleaseDesk/report.css', 0o644);
    this.fileModes.set('/demo/ReleaseDesk/diagram.svg', 0o644);
    this.fileModes.set('/demo/ReleaseDesk/release-chime.wav', 0o644);
    this.fileModes.set('/demo/ReleaseDesk/preview-card.png', 0o644);
    this.fileModes.set('/demo/ReleaseDesk/src/release.ts', 0o750);
    this.fileModes.set('/demo/ReleaseDesk/src/index.ts', 0o644);
    this.fileModes.set('/demo/ReleaseDesk/tests/release.test.ts', 0o644);
    this.fileModes.set('/demo/Notes', 0o755);
    this.fileModes.set('/demo/Notes/architecture.md', 0o644);
    this.fileModes.set('/demo/Notes/release-checklist.md', 0o644);
    this.starredData = [];
    this.leaderIds = [];
    this.standingRevision = 1;
    this.standingData = [
      demoRecord(
        ['id', 'machine_id', 'directory', 'actions', 'conditions', 'quote', 'source', 'granted_at', 'reversible'],
        ['sa_demo_release', DEMO_MACHINE, '/demo/ReleaseDesk', ['merge', 'push'], ['ci_green', 'no_conflicts'],
          'Always merge and push ReleaseDesk when all checks are green.', 'Main conversation', '2026-11-26T10:15:00Z', true]
      ),
      demoRecord(
        ['id', 'machine_id', 'directory', 'actions', 'conditions', 'quote', 'source', 'granted_at', 'reversible'],
        ['sa_demo_deploy', DEMO_MACHINE, '/demo/Notes', ['deploy-test', 'send'], [],
          'Deploy Notes to test and send summary updates.',
          'Suggested rule: the same answer 3 times in 14 days, confirmed with Always.', '2026-11-25T14:20:00Z', false]
      )
    ];
    this.alwaysGrantsByConversation = new Map();
    this.alwaysGrantsByConversation.set(this.mainId, [
      demoRecord(['key_hash', 'tool_name', 'created_at'], ['a'.repeat(64), 'Bash', '2026-11-27T08:50:00Z'])
    ]);
    this.pinsData = demoRecord(['spaces', 'sessions'], [[], []]);
    this.mutesData = demoRecord(['spaces', 'sessions', 'allowed'], [[], [], []]);
    const capabilities: DemoRecord = demoRecord(
      ['read', 'send', 'approve', 'interrupt', 'terminal', 'close', 'rename', 'rewind', 'edit_in_place', 'rewind_code'],
      [true, true, true, true, true, true, true, true, true, true]
    );
    const session = (id: string, title: string, state: string, status: string, cwd: string, branch: string,
      launcher: string, model: string, lastText: string): DemoRecord => demoRecord(
      ['id', 'session_id', 'machine_id', 'manager', 'title', 'state', 'status', 'cwd', 'repo_root', 'worktree', 'branch', 'git_branch', 'space_name',
        'source_kind', 'capabilities', 'pane_id', 'slot_name', 'launcher', 'model', 'last_text', 'assistant', 'archived', 'read_only', 'can_fork', 'updated_at'],
      [id, id, DEMO_MACHINE, DEMO_MANAGER, title, state, status, cwd, '/demo/ReleaseDesk', cwd, branch, branch, 'ReleaseDesk', 'live',
        cloneRecord(capabilities), 'demo:pane-' + id, title, launcher, model, lastText, false, false, false, true, '2026-11-27T09:00:00Z']);
    const changelog = session('demo-agent-changelog', 'Prepare the changelog', 'working', 'working', '/demo/ReleaseDesk', 'docs', 'codex', 'gpt-5.3-codex', 'Drafting v2.4 changelog & verifying diffs...');
    const coverageId = 'demo-agent-changelog@coverage';
    changelog['subagents'] = [demoRecord(['id', 'session_id', 'description', 'running', 'status', 'last_text'],
      ['coverage', coverageId, 'Check release-note coverage', false, 'done', 'Each change has a release note.'])];
    const changelogCaps = Wire.object(changelog, 'capabilities');
    changelogCaps['queue_send_now'] = true;
    changelogCaps['modes'] = true;
    changelog['capabilities'] = changelogCaps;
    changelog['effort'] = 'medium';
    changelog['efforts'] = ['low', 'medium', 'high', 'xhigh'];
    changelog['service_tiers'] = [
      demoRecord(['id', 'name'], ['default', 'Standard']),
      demoRecord(['id', 'name', 'description'], ['priority', 'Fast', 'Uses more quota'])
    ];
    changelog['service_tier'] = 'default';
    changelog['queued'] = ['Include Mate XT 2 tri-fold notes', 'Double-check zh_CN strings'];
    changelog['queued_relayed'] = 0;
    changelog['context_tokens'] = 168000;
    changelog['context_window'] = 200000;
    const archivedAgent = session('demo-agent-archived', 'Audit Q4 release tags', 'idle', 'offline', '/demo/ReleaseDesk', 'release/q4', 'claude', 'claude-sonnet-4-6', 'Archived release audit session from last week.');
    archivedAgent['archived'] = true;
    archivedAgent['updated_at'] = '2026-11-24T17:15:00Z';
    const reviewAgent = session('demo-agent-review', 'Review release checks', 'needs_you', 'idle', '/demo/ReleaseDesk', 'main', 'claude', 'claude-sonnet-4-6', 'Release audit ready · Awaiting plan approval');
    reviewAgent['context_tokens'] = 64000;
    reviewAgent['context_window'] = 200000;
    reviewAgent['state_since'] = new Date(Date.now() - 12 * 60000).toISOString();
    reviewAgent['deadline'] = new Date(Date.now() + 42 * 60000).toISOString();
    reviewAgent['prompt_cache'] = demoRecord(['cache_read', 'cache_write', 'in', 'hit_rate', 'expires_at'], [54000, 3200, 6800, 0.89, new Date(Date.now() + 240000).toISOString()]);
    this.sessionsData = [
      reviewAgent,
      changelog,
      session('demo-agent-notes', 'Organize project notes', 'unread', 'done', '/demo/Notes', 'main', 'claude', 'claude-opus-4-6', 'Grouped 14 architecture notes by milestone.'),
      archivedAgent
    ];
    const mainSuggestions: DemoRecord[] = [
      demoRecord(['text', 'risky'], ['Summarize open release blockers', false]),
      demoRecord(['text', 'risky'], ['Show recent token usage', false]),
      demoRecord(['text', 'risky'], ['Run git push origin main', true])
    ];
    const mainServiceTiers: DemoRecord[] = [
      demoRecord(['id', 'name'], ['default', 'Standard']),
      demoRecord(['id', 'name', 'description'], ['priority', 'Fast', 'Uses more quota'])
    ];
    const mainCaps = demoRecord(['read', 'send', 'modes', 'rewind', 'edit_in_place', 'rewind_code'], [true, true, true, true, true, false]);
    const assistantCaps = demoRecord(['read', 'send', 'rewind', 'edit_in_place', 'rewind_code'], [true, true, true, true, false]);
    this.conversationsData = [
      demoRecord(['id', 'session_id', 'machine_id', 'manager', 'title', 'main', 'kind', 'origin', 'archived', 'can_fork', 'assistant', 'launcher', 'model', 'effort', 'efforts', 'service_tiers', 'service_tier', 'capabilities', 'suggestions', 'updated_at', 'last_text'],
        [this.mainId, this.mainId, DEMO_MACHINE, DEMO_MANAGER, 'Main conversation', true, 'main', 'user', false, false, true, 'codex', 'gpt-5.3-codex', 'medium', ['low', 'medium', 'high', 'xhigh'], mainServiceTiers, 'default', mainCaps, mainSuggestions, '2026-11-27T09:00:00Z', 'Ready to explore the local Persona demo.']),
      demoRecord(['id', 'session_id', 'machine_id', 'manager', 'title', 'main', 'kind', 'origin', 'archived', 'can_fork', 'assistant', 'capabilities', 'updated_at', 'last_text'],
        ['demo-recent-review', 'demo-recent-review', DEMO_MACHINE, DEMO_MANAGER, 'Release checklist', false, 'recent', 'user', false, true, true, cloneRecord(assistantCaps), '2026-11-27T08:40:00Z', 'Start with the release checks, then confirm the changelog and open issues.']),
      demoRecord(['id', 'session_id', 'machine_id', 'manager', 'title', 'main', 'kind', 'origin', 'automatic', 'archived', 'can_fork', 'assistant', 'capabilities', 'updated_at', 'last_text'],
        ['demo-auto-summary', 'demo-auto-summary', DEMO_MACHINE, DEMO_MANAGER, 'Daily summary', false, 'automatic', 'task', true, false, true, true, cloneRecord(assistantCaps), '2026-11-27T07:30:00Z', 'Three sample tasks are ready to inspect in this local demo.']),
      demoRecord(['id', 'session_id', 'machine_id', 'manager', 'title', 'main', 'kind', 'origin', 'archived', 'can_fork', 'assistant', 'updated_at', 'last_text'],
        ['demo-archived-notes', 'demo-archived-notes', DEMO_MACHINE, DEMO_MANAGER, 'Q4 design review notes', false, 'recent', 'user', true, true, true, '2026-11-25T16:30:00Z', 'Summarized the Q4 Liquid Glass token alignment across iOS and HarmonyOS.']),
      demoRecord(['id', 'session_id', 'machine_id', 'manager', 'title', 'main', 'kind', 'origin', 'space', 'archived', 'can_fork', 'assistant', 'capabilities', 'updated_at', 'last_text'],
        ['demo-space-release-ops', 'demo-space-release-ops', DEMO_MACHINE, DEMO_MANAGER, 'Release Operations kickoff', false, 'recent', 'user', 'release-ops', false, true, true, cloneRecord(assistantCaps), '2026-11-27T09:05:00Z', 'Tracking release readiness checklists, build sign-off, and rollout tasks.'])
    ];
    this.transcripts.set(this.transcriptKey(DEMO_MACHINE, 'demo-space-release-ops'), [
      this.item('user', 'What is open in Release Operations right now?'),
      this.item('assistant', 'Release candidate v2.4 has 42/42 host suites passing. Two checklist items remain before final sign-off.')
    ]);
    this.tracksData = [
      demoRecord(
        ['slug', 'kind', 'title', 'icon', 'description', 'default_categories', 'template', 'config', 'builtin', 'archived', 'revision'],
        [
          'health', 'health', 'Health', 'leaf', 'Personal health and wellness.', ['health'], '',
          demoRecord(['schema', 'default_categories', 'sidebar'], [1, ['health'], demoRecord(['group', 'order', 'icon'], ['spaces', 0, 'leaf'])]),
          true, false, 1
        ]
      ),
      demoRecord(
        ['slug', 'kind', 'title', 'icon', 'description', 'default_categories', 'template', 'config', 'builtin', 'archived', 'revision'],
        [
          'release-ops', 'space', 'Release Operations', 'layers',
          'Coordinates release checklists, build readiness, and rollout sign-off.',
          ['finance'], '',
          demoRecord(['schema', 'default_categories', 'sidebar'], [1, ['finance'], demoRecord(['group', 'order', 'icon'], ['spaces', 1, 'layers'])]),
          false, false, 1
        ]
      )
    ];
    this.trackKindsData = [
      demoRecord(
        ['slug', 'title', 'config', 'builtin', 'revision', 'disabled', 'warnings'],
        [
          'space', 'Space',
          demoRecord(['schema', 'default_categories', 'sidebar'], [1, [], demoRecord(['group', 'order', 'icon'], ['spaces', 1, 'layers'])]),
          true, 1, '', []
        ]
      )
    ];
    this.spaceMds = new Map();
    this.spaceMds.set('release-ops', demoRecord(
      ['content', 'digest', 'state'],
      [
        '# Release Operations\n\nKeep release checklists, HarmonyOS build gates, and rollout sign-off notes together.\n\n<!-- persona:managed:state:begin -->\nRelease candidate v2.4 is in verification with 42/42 host suites green.\n<!-- persona:managed:state:end -->\n',
        'demo-space-md-digest-1',
        'Release candidate v2.4 is in verification with 42/42 host suites green.'
      ]
    ));
    this.directionsData = [
      demoRecord(
        ['id', 'name', 'secretary', 'counts', 'running', 'tasks', 'external', 'sessions'],
        [
          'demo-dir-release',
          'Release Readiness',
          false,
          demoRecord(['working', 'needs_you', 'stuck', 'review', 'planned', 'done'], [1, 1, 0, 1, 0, 1]),
          true,
          [
            demoRecord(['id', 'title', 'state', 'agents'], [
              'demo-todo-release',
              'Review the release checklist',
              'needs_you',
              [demoRecord(['machine_id', 'session_id', 'title', 'agent', 'state', 'children'], [
                DEMO_MACHINE, 'demo-agent-review', 'Review release checks', 'claude', 'needs_you', []
              ])]
            ]),
            demoRecord(['id', 'title', 'state', 'agents'], [
              'demo-todo-docs',
              'Prepare release notes',
              'working',
              [demoRecord(['machine_id', 'session_id', 'title', 'agent', 'state', 'children'], [
                DEMO_MACHINE, 'demo-agent-changelog', 'Prepare the changelog', 'codex', 'working', []
              ])]
            ])
          ],
          false,
          [
            demoRecord(['machine_id', 'session_id', 'title', 'source', 'at', 'state'], [
              DEMO_MACHINE, 'demo-agent-review', 'Review release checks', 'owner', '2026-11-27T08:50:00Z', 'needs_you'
            ]),
            demoRecord(['machine_id', 'session_id', 'title', 'source', 'at', 'state'], [
              DEMO_MACHINE, 'demo-recent-review', 'Release checklist', 'leader', '2026-11-27T08:40:00Z', 'working'
            ])
          ]
        ]
      )
    ];
    this.lnModeEnabled = true;
    const now = new Date();
    const todayAt = (hours: number, mins: number): string => {
      const d = new Date(now.getFullYear(), now.getMonth(), now.getDate(), hours, mins, 0, 0);
      return d.toISOString();
    };
    this.pushInterceptsData = [
      demoRecord(
        ['at', 'level', 'reason', 'summary', 'manager', 'machine_id', 'session_id', 'todo_id'],
        [todayAt(0, 15), 'P1', 'ln_dedup_12h', 'Release audit plan is waiting for sign-off', DEMO_MANAGER, DEMO_MACHINE, 'demo-agent-review', 'demo-todo-release']
      ),
      demoRecord(
        ['at', 'level', 'reason', 'summary', 'manager', 'also'],
        [todayAt(0, 5), 'P2', 'ln_p2_silent', 'Background build cache scan completed cleanly', DEMO_MANAGER, ['Nightly artifact retention check passed']]
      )
    ];
    this.ownerReplyApproval = false;
    this.persistentOwnerActionCards = false;
    this.ownerReplyApprovalPhrases = ['发', '同意'];
    const htmlCardMessage = 'Interactive release scorecard and rich file previews (`metrics.csv`, `benchmarks.tsv`, `release-analysis.ipynb`, `release-report.html`, `release-chime.wav`, `preview-card.png`) are ready in `/demo/ReleaseDesk`.\n\n```persona-view\n' +
      JSON.stringify(DEMO_HTML_VIEW_BLOCK) + '\n```';
    const htmlCardItem = this.item('assistant', htmlCardMessage);
    this.demoMainHtmlItemId = Wire.text(htmlCardItem, 'id');
    this.demoMainHtmlBlockKey = this.demoMainHtmlItemId + '/0';
    this.transcripts.set(this.transcriptKey(DEMO_MACHINE, this.mainId), [
      this.item('assistant', 'Ready to explore the local Persona demo. Messages stay on this device and do not reach an agent or service.'),
      this.item('assistant', '### What you can preview offline\n- **Agents & Live Workbench** — inspect rich Markdown reports, code blocks, diffs, files, and terminal output\n- **Needs You Queue** — approve or decline the open release plan in *Review release checks*\n- **Machines & Quota** — browse live-shaped CPU, memory, per-core load, and subscription windows\n- **Inbox & To-Dos** — reply to sample threads, hand off items, or complete tasks'),
      htmlCardItem
    ]);
    const mainItems = this.transcripts.get(this.transcriptKey(DEMO_MACHINE, this.mainId)) || [];
    if (mainItems.length >= 2) {
      mainItems[1]['usage'] = [demoRecord(['in', 'out', 'cache_read', 'cache_write'], [820, 460, 14800, 1200])];
    }
    const mainSourceId = mainItems.length > 0 ? Wire.text(mainItems[0], 'id') : '';
    this.conversationTopicsData.set(this.mainId, demoRecord(
      ['logical_conversation_id', 'goal', 'version', 'covered_through_item_id', 'freshness', 'persistent', 'updated_at', 'counts', 'topics'],
      [
        this.mainId,
        'Coordinate v2.4 release sign-off and parity checks',
        1,
        mainSourceId,
        'fresh',
        true,
        '2026-11-27T09:05:00Z',
        demoRecord(['needs_action', 'handed_off', 'resolved', 'total'], [1, 1, 1, 3]),
        [
          demoRecord(
            ['id', 'title', 'status', 'resolution', 'todo_id', 'source_item_id', 'source_state', 'updated_at'],
            ['demo-topic-1', 'Confirm final release checklist sign-off', 'needs_action', '', 'demo-todo-release', mainSourceId, mainSourceId ? 'available' : 'missing', '2026-11-27T09:00:00Z']
          ),
          demoRecord(
            ['id', 'title', 'status', 'resolution', 'todo_id', 'source_item_id', 'source_state', 'todo', 'updated_at'],
            [
              'demo-topic-2',
              'Prepare v2.4 HarmonyOS release notes',
              'handed_off',
              'Handed off to Prepare release notes to-do',
              'demo-todo-docs',
              '',
              'unknown',
              demoRecord(['state', 'summary'], ['available', demoRecord(['phase', 'reason'], ['working', ''])]),
              '2026-11-27T08:55:00Z'
            ]
          ),
          demoRecord(
            ['id', 'title', 'status', 'resolution', 'todo_id', 'source_item_id', 'source_state', 'updated_at'],
            ['demo-topic-3', 'Verify host replay and privacy checks', 'resolved', 'All 42 host suites passed cleanly', '', mainSourceId, mainSourceId ? 'available' : 'missing', '2026-11-27T08:40:00Z']
          )
        ]
      ]
    ));
    const recentReviewItems = [
      this.item('user', 'What should I review before the release?'),
      this.item('assistant', 'Start with the release checks, then confirm the changelog and open issues.\n\n| Area | Status | Notes |\n| --- | --- | --- |\n| Host tests | Pass | 42/42 suites green |\n| Diff review | Needs You | Awaiting plan sign-off |\n| Docs | Working | Changelog draft in progress |')
    ];
    this.transcripts.set(this.transcriptKey(DEMO_MACHINE, 'demo-recent-review'), recentReviewItems);
    const tailAnchorId = Wire.text(recentReviewItems[1], 'id');
    const tailItems = [
      this.item('user', 'Check mobile keyboard avoidance before tagging'),
      this.item('assistant', 'Verified compact keyboard avoidance and SafeArea bottom lift across slab and foldable.')
    ];
    this.demoBranches.set('demo-tail-recent-1', demoRecord(
      ['branch_id', 'group_id', 'anchor_item_id', 'replaced_item_id', 'version_index', 'kind', 'read_only', 'partial', 'item_count', 'created_at', 'items', 'feed'],
      ['demo-tail-recent-1', 'demo-bg-recent-tail', tailAnchorId, Wire.text(tailItems[0], 'id'), 1, 'rewind', true, false, tailItems.length, '2026-11-27T08:41:00Z', tailItems, []]
    ));
    this.demoTailBranches.set(this.transcriptKey(DEMO_MACHINE, 'demo-recent-review'), [
      demoRecord(
        ['branch_id', 'group_id', 'anchor_item_id', 'kind', 'preview', 'item_count', 'created_at'],
        ['demo-tail-recent-1', 'demo-bg-recent-tail', tailAnchorId, 'rewind', 'Check mobile keyboard avoidance before tagging', 2, '2026-11-27T08:41:00Z']
      )
    ]);
    this.transcripts.set(this.transcriptKey(DEMO_MACHINE, 'demo-auto-summary'), [
      this.item('assistant', 'Three sample tasks are ready to inspect in this local demo:\n1. **Review release checks** (`needs_you`) — pre-release verification & open plan\n2. **Prepare the changelog** (`working`) — drafting highlights & bug fixes\n3. **Organize project notes** (`unread`) — finished architecture summary')
    ]);
    const reviewAgentItems = [
      this.item('user', 'Run the pre-release audit across ReleaseDesk and summarize what changed.'),
      this.item('assistant', 'The release checklist is ready for review.'),
      this.item('user', 'Show the detailed audit report and verification gate.'),
      this.item('assistant', '### Release Audit Summary\n\nAll host test suites passed and two files in `ReleaseDesk` are ready for sign-off.\n\n| Check | Result | Duration |\n| --- | --- | --- |\n| Unit & Domain Suite | Passed (42/42) | 1.8s |\n| Schema & Privacy Guard | Clean | 0.4s |\n| Bundle Packaging | Verified | 0.9s |\n\n```ts\nexport function verifyReleaseGate(checks: CheckResult[]): boolean {\n  return checks.every((item) => item.passed && !item.skipped);\n}\n```\n\n> A sample plan is waiting for your decision below.')
    ];
    const reviewAnchorId = Wire.text(reviewAgentItems[1], 'id');
    const reviewV2Id = Wire.text(reviewAgentItems[2], 'id');
    const reviewPrevItems = [
      this.item('user', 'Show the quick pre-release status.'),
      this.item('assistant', 'Quick status: 42/42 host suites green; awaiting final sign-off.')
    ];
    this.demoBranches.set('demo-br-review-1', demoRecord(
      ['branch_id', 'group_id', 'anchor_item_id', 'replaced_item_id', 'superseded_by_item_id', 'version_index', 'kind', 'read_only', 'partial', 'item_count', 'created_at', 'items', 'feed'],
      ['demo-br-review-1', 'demo-bg-review', reviewAnchorId, Wire.text(reviewPrevItems[0], 'id'), reviewV2Id, 1, 'edit', true, false, reviewPrevItems.length, '2026-11-27T08:42:00Z', reviewPrevItems, []]
    ));
    const reviewVersions: DemoRecord[] = [
      demoRecord(['branch_id', 'version_index', 'kind', 'preview', 'item_count', 'created_at'], ['demo-br-review-1', 1, 'edit', 'Show the quick pre-release status.', 2, '2026-11-27T08:42:00Z']),
      demoRecord(['version_index', 'current', 'item_id', 'preview'], [2, true, reviewV2Id, 'Show the detailed audit report and verification gate.'])
    ];
    this.demoGroupVersions.set('demo-bg-review', cloneRecords(reviewVersions));
    reviewAgentItems[2]['branch_group'] = demoRecord(
      ['group_id', 'anchor_item_id', 'current_index', 'total', 'versions'],
      ['demo-bg-review', reviewAnchorId, 2, 2, reviewVersions]
    );
    reviewAgentItems[3]['usage'] = [demoRecord(['in', 'out', 'cache_read', 'cache_write'], [1400, 920, 48600, 2400])];
    reviewAgentItems[3]['unread'] = true;
    this.transcripts.set(this.transcriptKey(DEMO_MACHINE, 'demo-agent-review'), reviewAgentItems);
    this.transcripts.set(this.transcriptKey(DEMO_MACHINE, 'demo-agent-changelog'), [
      this.item('user', 'Prepare a concise changelog draft.'),
      this.thinkingItem('Reviewing recent HarmonyOS UI commits and ReleaseDesk diff summary before drafting the v2.4 changelog.'),
      this.toolUseItem('Read', 'demo-changelog-read', demoRecord(['file_path'], ['/demo/ReleaseDesk/CHANGELOG.md'])),
      this.toolResultItem('demo-changelog-read', '# v2.4.0\n- Foldable 3-column Live Workbench\n- Liquid Glass card hierarchy'),
      this.toolUseItem('Edit', 'demo-changelog-edit', demoRecord(['file_path', 'old_string', 'new_string'], [
        '/demo/ReleaseDesk/src/release.ts',
        'export function verifyReleaseGate(checks: CheckResult[]): boolean {\n  return checks.every((item) => item.passed);\n}',
        'export function verifyReleaseGate(checks: CheckResult[]): boolean {\n  return checks.every((item) => item.passed && !item.skipped);\n}'
      ])),
      this.toolResultItem('demo-changelog-edit', 'Updated /demo/ReleaseDesk/src/release.ts (+1/-1)'),
      this.toolUseItem('Bash', 'demo-changelog-test', demoRecord(['command', 'description'], ['npm test -- release-gate', 'Run release-gate checks'])),
      this.toolResultItem('demo-changelog-test', '42 passed, 0 failed (1.4s)'),
      this.item('assistant', 'The local draft groups the sample changes by feature and fix.\n\n### Highlights\n- **Foldable Workbench**: side-by-side Pulse, Code, and Machines panes\n- **Liquid Glass**: borderless inset-grouped cards across light & dark schemes\n\n### Fixes\n- Normalized per-core load labels (`Load 2.4 · 0.2/core`)\n- Prevented duplicate row subtitles on narrow screens\n\n```typescript\nexport interface ReleaseGateCheck {\n  readonly suite: string;\n  readonly passed: number;\n  readonly skipped: number;\n}\n\nexport function verifyReleaseGate(checks: readonly ReleaseGateCheck[]): boolean {\n  return checks.length > 0 && checks.every((item) => item.passed > 0 && item.skipped === 0);\n}\n```')
    ]);
    this.transcripts.set(this.transcriptKey(DEMO_MACHINE, coverageId), [
      this.item('user', 'Compare /demo/ReleaseDesk/CHANGELOG.md with the release checklist and list any missing entries.'),
      this.item('assistant', 'Checked the changelog against the release checklist. Each change has a release note.')
    ]);
    this.transcripts.set(this.transcriptKey(DEMO_MACHINE, 'demo-agent-notes'), [
      this.item('user', 'Summarize the architectural notes in `/demo/Notes`.'),
      this.item('assistant', 'The sample notes are organized. This session is complete.\n\n- **Navigation**: 3-column tri-fold layout scales cleanly from 360vp to 1060vp+\n- **Offline Safety**: Demo data stays strictly in memory on-device')
    ]);
    this.transcripts.set(this.transcriptKey(DEMO_MACHINE, 'demo-archived-notes'), [
      this.item('user', 'Capture the Q4 design system alignment decisions.'),
      this.item('assistant', 'Summarized the Q4 Liquid Glass token alignment across iOS and HarmonyOS, including 44vp touch targets and semantic status washes.')
    ]);
    this.transcripts.set(this.transcriptKey(DEMO_MACHINE, 'demo-agent-archived'), [
      this.item('user', 'Audit the Q4 release tags and archive when done.'),
      this.item('assistant', 'Tagged and verified Q4 release artifacts. Ready for archive.')
    ]);
    const recentItems = this.transcripts.get(this.transcriptKey(DEMO_MACHINE, 'demo-recent-review')) || [];
    const reviewItems = this.transcripts.get(this.transcriptKey(DEMO_MACHINE, 'demo-agent-review')) || [];
    if (recentItems.length >= 2) {
      this.starredData.push(demoRecord(
        ['id', 'machine_id', 'session_id', 'item_id', 'conversation', 'role', 'title', 'speaker', 'written_at', 'starred_at', 'text'],
        ['demo-star-1', DEMO_MACHINE, 'demo-recent-review', Wire.text(recentItems[1], 'id'), 'assistant', 'assistant',
          'Release checklist', 'Persona', '2026-11-27T08:40:00Z', '2026-11-27T08:45:00Z', Wire.text(recentItems[1], 'text')]
      ));
    }
    if (reviewItems.length >= 4) {
      this.starredData.push(demoRecord(
        ['id', 'machine_id', 'session_id', 'item_id', 'conversation', 'role', 'title', 'speaker', 'written_at', 'starred_at', 'text'],
        ['demo-star-2', DEMO_MACHINE, 'demo-agent-review', Wire.text(reviewItems[3], 'id'), 'agent', 'assistant',
          'Review release checks', 'Claude', '2026-11-27T08:50:00Z', '2026-11-27T08:52:00Z', Wire.text(reviewItems[3], 'text')]
      ));
    }
    const demoRuleSuggestion = demoRecord(
      ['id', 'kind', 'text', 'creates', 'count', 'scope'],
      [
        'demo-rule-suggest-1',
        'task_trust',
        'Always start ReleaseDesk review tasks directly?',
        'tasks.trust',
        3,
        demoRecord(['machine_id', 'machine', 'directory'], [DEMO_MACHINE, 'My Mac', '/demo/ReleaseDesk'])
      ]
    );
    const askedAtDemo = new Date(Date.now() - 12 * 60000).toISOString();
    const deadlineDemo = new Date(Date.now() + 42 * 60000).toISOString();
    this.interactionsData = [demoRecord(['id', 'machine_id', 'session_id', 'manager', 'status', 'revision', 'created_at', 'deadline', 'suggestion', 'interaction'], [
      'demo-plan-review', DEMO_MACHINE, 'demo-agent-review', DEMO_MANAGER, 'open', 'demo-rev-1', askedAtDemo, deadlineDemo, cloneRecord(demoRuleSuggestion),
      demoRecord(['id', 'kind', 'plan', 'status', 'created_at', 'deadline', 'suggestion'], ['demo-plan-review', 'plan', 'Run the sample release checklist in this local demo?', 'open', askedAtDemo, deadlineDemo, cloneRecord(demoRuleSuggestion)])
    ])];
    this.todosData = [
      demoRecord(['id', 'manager', 'title', 'notes', 'state', 'status', 'stage', 'origin', 'created_at', 'updated_at', 'supervision', 'agents', 'spaces'], [
        'demo-todo-release', DEMO_MANAGER, 'Review the release checklist', 'Check the sample release notes and confirm the open plan.',
        'needs_you', 'needs_you', 'review', this.mainId, '2026-11-10T08:00:00Z', '2026-11-27T08:50:00Z',
        demoRecord(['state', 'pending_since'], ['user_check', '2026-11-27T08:50:00Z']),
        [demoRecord(
          ['machine_id', 'session_id', 'title', 'cwd', 'agent', 'source', 'linked_at'],
          [DEMO_MACHINE, 'demo-agent-review', 'Review release checks', '/demo/ReleaseDesk', '', 'manual', '2026-11-11T09:00:00Z'])], []]),
      demoRecord(['id', 'manager', 'title', 'notes', 'state', 'status', 'stage', 'origin', 'created_at', 'updated_at', 'agents', 'spaces', 'pr_url', 'wait'], [
        'demo-todo-docs', DEMO_MANAGER, 'Prepare release notes', 'Collect the sample changes in one concise note.',
        'working', 'working', 'develop', this.mainId, '2026-11-10T09:00:00Z', '2026-11-27T08:55:00Z', [demoRecord(
          ['machine_id', 'session_id', 'title', 'cwd', 'agent', 'source', 'linked_at'],
          [DEMO_MACHINE, 'demo-agent-changelog', 'Prepare the changelog', '/demo/ReleaseDesk', 'codex', 'manual', '2026-11-27T08:55:00Z'])], [],
        'https://github.com/example/releasedesk/pull/142',
        demoRecord(['kind', 'waiting_on', 'reason', 'url', 'pr_blockers', 'since'], [
          'pr_merge', 'PR #142', 'Update HarmonyOS release notes', 'https://github.com/example/releasedesk/pull/142',
          ['review_required', 'checks_pending'], '2026-11-27T08:00:00Z'
        ])]),
      demoRecord(['id', 'manager', 'title', 'notes', 'state', 'status', 'origin', 'done_at', 'created_at', 'updated_at', 'agents', 'spaces'], [
        'demo-todo-done', DEMO_MANAGER, 'Check the example project', 'This sample task is complete.', 'done', 'done',
        this.mainId, '2026-11-10T10:00:00Z', '2026-11-09T10:00:00Z', '2026-11-10T10:00:00Z', [], []])
    ];
    this.todoDecisionsData.set('demo-todo-release', [
      demoRecord(
        ['id', 'todo_id', 'question', 'choice', 'reason', 'source', 'source_machine', 'source_session', 'source_message', 'supersedes_id', 'superseded_by', 'created_at'],
        ['demo-dec-release-1', 'demo-todo-release', 'Rollout cadence for Wave 7?', 'Split across two builds', 'Keep initial diff smaller', 'manual', '', '', '', '', 'demo-dec-release-2', '2026-11-26T10:00:00Z']
      ),
      demoRecord(
        ['id', 'todo_id', 'question', 'choice', 'reason', 'source', 'source_machine', 'source_session', 'source_message', 'supersedes_id', 'superseded_by', 'created_at'],
        ['demo-dec-release-2', 'demo-todo-release', 'Rollout cadence for Wave 7?', 'Ship full parity pack together', 'All 5 features verified end-to-end', 'manual', '', '', '', 'demo-dec-release-1', '', '2026-11-27T08:20:00Z']
      ),
      demoRecord(
        ['id', 'todo_id', 'question', 'choice', 'reason', 'source', 'source_machine', 'source_session', 'source_message', 'supersedes_id', 'superseded_by', 'created_at'],
        ['demo-dec-release-3', 'demo-todo-release', 'Require zero hardcoded hex literals?', 'Enforce Colors.* and Tokens.*', 'Match Design System Wave 5 rules', 'card', DEMO_MACHINE, 'demo-agent-review', 'demo-item-card', '', '', '2026-11-27T08:45:00Z']
      )
    ]);
    this.todoDecisionsData.set('demo-todo-docs', [
      demoRecord(
        ['id', 'todo_id', 'question', 'choice', 'reason', 'source', 'source_machine', 'source_session', 'source_message', 'supersedes_id', 'superseded_by', 'created_at'],
        ['demo-dec-docs-1', 'demo-todo-docs', 'Target devices for changelog notes?', 'Phone, Foldable, and Mate XT 2', 'Cover all adaptive breakpoints', 'outcome', '', '', '', '', '', '2026-11-27T08:50:00Z']
      )
    ]);
    const demoChatNotes = this.knowledgeEntry('chats', 'demo-chat-notes', 'Planning discussion', 'A synthetic discussion about the sample release.', 'The team agreed to review the plan before preparing the release notes.', ['demo', 'planning']);
    demoChatNotes['recent'] = '## 2026-11-11\n- 08:15 Mina Example: Can someone review the sample release checklist?\n- 08:20 Demo user: Checking now.';
    const demoRecordingNotes = this.knowledgeEntry('recordings', 'demo-recording-notes', 'Planning notes', 'A synthetic recording entry.', 'No audio file or personal recording is stored in the local demo.', ['demo', 'planning']);
    const recMeta = Wire.object(demoRecordingNotes, 'meta');
    recMeta['started_at'] = '2026-11-27T08:00:00Z';
    recMeta['duration'] = 420;
    recMeta['complete'] = true;
    recMeta['bookmarks'] = [
      demoRecord(['at', 'label'], [140, 'Ship parity pack together']),
      demoRecord(['at', 'label'], [320, 'Heatmap window decision'])
    ];
    demoRecordingNotes['meta'] = recMeta;
    demoRecordingNotes['segments'] = [
      demoRecord(['start', 'speaker', 'text'], [18, 'Mina', 'Let us review the release checklist and confirm all verification gates before tagging.']),
      demoRecord(['start', 'speaker', 'text'], [140, 'Alex', 'Should we ship Token Usage and Workspace parity together in one parity pack?']),
      demoRecord(['start', 'speaker', 'text'], [235, 'Mina', 'Yes, ship together in one parity pack after full verification passes on HarmonyOS.']),
      demoRecord(['start', 'speaker', 'text'], [320, 'Alex', 'On compact phones, keep the 12-week heatmap compact so Usage by Project stays visible.']),
      demoRecord(['start', 'speaker', 'text'], [390, 'Mina', 'Agreed. Let us record the decision on the release checklist to-do.'])
    ];
    demoRecordingNotes['minutes'] = demoRecord(['version', 'markdown', 'actions', 'debates'], [
      1,
      '### Summary\nReviewed the release checklist and agreed on staged rollout timing.',
      [demoRecord(['id', 'what'], ['demo-action-1', 'Confirm release checklist sign-off'])],
      [
        demoRecord(['question', 'topic', 'status', 'at', 'positions', 'outcome'], [
          'Ship Token Usage and Workspace parity together?',
          'Release scope',
          'settled',
          140,
          [
            demoRecord(['stance', 'at', 'who'], ['Ship together in one parity pack', 142, 'Mina']),
            demoRecord(['stance', 'at', 'who'], ['Split across two minor builds', 188, 'Alex'])
          ],
          demoRecord(['text', 'at', 'decision'], ['Ship together in one parity pack after full verification', 240, 0])
        ]),
        demoRecord(['question', 'topic', 'status', 'at', 'positions'], [
          'Default heatmap window on compact phones',
          'Usage UI',
          'open',
          320,
          [
            demoRecord(['stance', 'at', 'who'], ['Show 12 weeks for full trend context', 325, 'Alex']),
            demoRecord(['stance', 'at', 'who'], ['Show 8 weeks on narrow screens', 360, 'Mina'])
          ]
        ])
      ]
    ]);
    this.knowledgeData = [
      this.knowledgeEntry('projects', 'demo-project-release', 'Release Desk', 'A sample project for trying the local workspace.', 'The Release Desk example keeps the checklist, release notes, and follow-up tasks together.', ['demo', 'release'], demoRecord(['kind', 'status', 'dirs'], ['short', 'active', [DEMO_MACHINE + ':/demo/ReleaseDesk']])),
      this.knowledgeEntry('docs', 'demo-doc-release', 'Release checklist', 'A short checklist for the example release.', '1. Review the plan.\n2. Check the changelog.\n3. Close or reopen the follow-up task.', ['demo', 'checklist']),
      demoChatNotes,
      this.knowledgeEntry('people', 'demo-person-reviewer', 'Alex Example', 'A sample reviewer in the demo workspace.', 'This contact is synthetic and is not connected to a real account.', ['demo', 'review']),
      this.knowledgeEntry('meetings', 'demo-meeting-kickoff', 'Release kickoff', 'A sample meeting record.', 'Review scope, identify risks, and agree on the next step.', ['demo', 'release']),
      this.knowledgeEntry('events', 'demo-event-check', 'Checklist review', 'A sample project event.', 'The example checklist was added to the Release Desk project.', ['demo', 'checklist']),
      demoRecordingNotes
    ];
    this.mailData = [demoRecord(['account_id', 'mailbox', 'uid', 'message_id', 'subject', 'from', 'to', 'date', 'text', 'seen', 'attachments'], [
      DEMO_MAIL_ACCOUNT, 'INBOX', 42, '<demo-mail-42@example.test>', 'Release notes review',
      demoRecord(['name', 'email'], ['Alex Example', 'alex@example.test']),
      [demoRecord(['name', 'email'], ['Demo Inbox', 'inbox@example.test'])], '2026-11-11T08:30:00Z',
      'Could you review the sample release notes and share any missing items?', false, []
    ])];
    this.inboxData = [
      demoRecord(['id', 'manager', 'kind', 'source', 'account', 'account_name', 'title', 'sender', 'summary', 'state', 'unread', 'version', 'received_at', 'conversation', 'handoffs'], [
        'demo-inbox-lark', DEMO_MANAGER, 'inbox', 'lark', DEMO_LARK_ACCOUNT, 'Demo Team', 'Release room', 'Mina Example',
        'Can someone review the sample release checklist?', 'unread', true, 'demo-lark-v1', '2026-11-11T08:15:00Z',
        demoRecord(['source', 'id', 'account', 'name', 'start_position', 'topic'],
          ['lark', DEMO_LARK_CONVERSATION, DEMO_LARK_ACCOUNT, 'Release room', '1001', false]), []]),
      demoRecord(['id', 'manager', 'kind', 'source', 'account', 'account_name', 'title', 'sender', 'summary', 'state', 'unread', 'version', 'received_at', 'mail', 'reply_target', 'handoffs'], [
        'demo-inbox-mail', DEMO_MANAGER, 'inbox', 'mail', DEMO_MAIL_ACCOUNT, 'Demo Mailbox', 'Release notes review', 'Alex Example',
        'Could you review the sample release notes?', 'unread', true, 'demo-mail-v1', '2026-11-11T08:30:00Z',
        demoRecord(['account_id', 'mailbox', 'uids', 'account_name', 'from'], [DEMO_MAIL_ACCOUNT, 'INBOX', [42], 'Demo Mailbox',
          demoRecord(['name', 'email'], ['Alex Example', 'alex@example.test'])]),
        demoRecord(['uid', 'version'], [42, 'demo-mail-target-v1']), []]),
      demoRecord(['id', 'manager', 'kind', 'source', 'account', 'account_name', 'title', 'sender', 'summary', 'state', 'tier', 'unread', 'version', 'received_at', 'connector', 'handoffs'], [
        'demo-inbox-github', DEMO_MANAGER, 'inbox', 'github', 'github', 'GitHub', 'ReleaseDesk #142: Developer parity pack', 'Alex Example',
        'Review requested on PR #142 (feat/harmony-dev-rich-parity -> main)', 'unread', 'action', true, 'demo-gh-v1', '2026-11-27T08:45:00Z',
        demoRecord(['thread', 'reference', 'label', 'url', 'reply_to', 'can_reply'], [
          'example-org/releasedesk#142', '#142', 'Review requested',
          'https://github.com/example-org/releasedesk/pull/142', 'example-org/releasedesk#142', true
        ]), []])
    ];
    this.connectorThreads.set('github:example-org/releasedesk#142', demoRecord(['chat', 'messages'], [
      demoRecord(['id', 'name', 'kind', 'url', 'reply', 'state', 'author', 'branch', 'labels', 'body', 'body_format'], [
        'example-org/releasedesk#142', 'Developer & Rich Interaction Parity', 'pr',
        'https://github.com/example-org/releasedesk/pull/142', 'github_comment', 'open',
        demoRecord(['id', 'name'], ['alex-example', 'Alex Example']),
        demoRecord(['head', 'base'], ['feat/harmony-dev-rich-parity', 'main']),
        [
          demoRecord(['name', 'color'], ['harmony', '0055FF']),
          demoRecord(['name', 'color'], ['parity', '1D7A4C'])
        ],
        'Adds inbox connector threads, model speed control, file info & POSIX permissions, and chat share card PNG export.',
        'markdown'
      ]),
      [
        demoRecord(['id', 'at', 'sender', 'mine', 'event', 'text'], [
          'gh-1', '2026-11-27T08:00:00Z', demoRecord(['id', 'name'], ['alex-example', 'Alex Example']), false, true, 'Alex Example requested review from Release Team'
        ]),
        demoRecord(['id', 'at', 'sender', 'mine', 'event', 'kind', 'review', 'text'], [
          'gh-2', '2026-11-27T08:12:00Z', demoRecord(['id', 'name'], ['mina-example', 'Mina Example']), false, false, 'review', 'approved',
          'Verified 44vp touch targets and zero hardcoded hex literals across the new sheets.'
        ]),
        demoRecord(['id', 'at', 'sender', 'mine', 'event', 'kind', 'code', 'text'], [
          'gh-3', '2026-11-27T08:25:00Z', demoRecord(['id', 'name'], ['sam-example', 'Sam Example']), false, false, 'code',
          demoRecord(['path', 'line', 'hunk'], ['Core/ModelSpeed.ts', 42, '@@ -40,2 +40,3 @@\n+  return { service_tier: tier };']),
          'Confirmed `service_tier` is always dispatched alone.'
        ]),
        demoRecord(['id', 'at', 'sender', 'mine', 'event', 'kind', 'check'], [
          'gh-4', '2026-11-27T08:32:00Z', demoRecord(['id', 'name'], ['ci-bot', 'CI Runner']), false, false, 'check',
          demoRecord(['name', 'state', 'url'], ['HarmonyOS Host & HAP Build', 'success', 'https://github.com/example-org/releasedesk/actions/runs/142'])
        ]),
        demoRecord(['id', 'at', 'sender', 'mine', 'event', 'text'], [
          'gh-5', '2026-11-27T08:45:00Z', demoRecord(['id', 'name'], ['demo-you', 'Demo user']), true, false,
          'Thanks! Preparing the final PNG share card verification now.'
        ])
      ]
    ]));
    this.larkMessages = [
      demoRecord(['id', 'position', 'sender', 'sender_name', 'text', 'mine', 'state', 'can_reply', 'thread_kind', 'reactions'], [
        'demo-lark-message-1', '1001', demoRecord(['id', 'name'], ['demo-mina', 'Mina Example']), 'Mina Example',
        'Can someone review the sample release checklist?', false, 'unread', true, 'message', []]),
      demoRecord(['id', 'position', 'sender', 'sender_name', 'text', 'mine', 'state', 'can_reply', 'thread_kind', 'reactions'], [
        'demo-lark-message-2', '1002', demoRecord(['id', 'name'], ['demo-you', 'Demo user']), 'Demo user',
        'I will check the sample plan first.', true, 'read', true, 'message', []]),
      demoRecord(['id', 'position', 'sender', 'sender_name', 'text', 'mine', 'state', 'can_reply', 'thread_kind', 'thread_root', 'reactions'], [
        'demo-lark-message-3', '1003', demoRecord(['id', 'name'], ['demo-mina', 'Mina Example']), 'Mina Example',
        'Thanks. Leave a note here when you are done.', false, 'read', true, 'message', 'demo-lark-message-1', []])
    ];
  }

  /** `seed` is an explicit reset for callers that want the original sample data again. */
  seed(): DemoRoster { this.reset(); return this.roster(); }

  roster(): DemoRoster {
    const roster = new DemoRoster(); roster.features = this.features.slice(); roster.mainId = this.mainId; roster.leaders = this.leaderIds.slice();
    roster.machines = copyRows([this.machineData()], 'machine'); roster.sessions = copyRows(this.activeSessions(), 'session');
    roster.conversations = copyRows(this.conversationsData.filter((c: DemoRecord) => !Wire.text(c, 'space')), 'conversation'); roster.todos = copyRows(this.todosData, 'todo');
    roster.knowledge = copyRows(this.knowledgeData.filter((item: DemoRecord) => Wire.text(item, 'kind') === 'projects'), 'knowledge');
    roster.inbox = copyRows(this.inboxData, 'inbox');
    roster.sessions.forEach((row: ResourceRow) => row.group = DEMO_HUB);
    roster.machines.forEach((row: ResourceRow) => row.group = DEMO_HUB);
    roster.conversations.forEach((row: ResourceRow) => { row.group = DEMO_HUB; row.machine = DEMO_MACHINE; row.session = row.id; });
    roster.todos.forEach((row: ResourceRow) => row.group = DEMO_HUB);
    roster.knowledge.forEach((row: ResourceRow) => { row.group = DEMO_HUB; row.path = Wire.text(row.data(), 'kind'); });
    roster.inbox.forEach((row: ResourceRow) => row.group = DEMO_HUB);
    return roster;
  }

  /** Chat rows for the demo-specific ClientModel.loadChat path. */
  history(row: ResourceRow): ChatMessage[] {
    return this.historyItems(row).map((item: DemoRecord): ChatMessage => {
      const message = new ChatMessage(Wire.text(item, 'id'), Wire.text(item, 'role', 'assistant'), Wire.text(item, 'text'));
      message.at = Date.parse(Wire.text(item, 'ts')) || 0; message.itemId = message.id;
      return message;
    });
  }

  historyItems(row: ResourceRow): DemoRecord[] {
    const key = this.transcriptKey(row.machine || Wire.text(row.data(), 'machine_id'), row.session || row.id);
    return cloneRecords(this.transcripts.get(key) || []);
  }

  /** Returns branch history token and rewound tail branch summaries for a demo chat. */
  transcriptMeta(row: ResourceRow): DemoTranscriptMeta {
    const machine = row.machine || Wire.text(row.data(), 'machine_id');
    const session = row.session || row.id || Wire.text(row.data(), 'session_id');
    const key = this.transcriptKey(machine, session);
    return {
      history: this.transcriptHistory.get(key) || ('demo-hist-' + session),
      tailBranches: cloneRecords(this.demoTailBranches.get(key) || []),
    };
  }

  /** Add a user message and a clearly synthetic reply to this demo chat only. */
  sendLocal(row: ResourceRow, text: string): ChatMessage[] {
    const value = nonEmpty(text, MAX_TEXT_BYTES);
    const session = this.chatTarget(row);
    this.appendChat(Wire.text(session, 'machine_id'), Wire.text(session, 'session_id'), value, 'local-send-' + (++this.counter));
    return this.history(row);
  }

  async call(path: string, method: string = 'GET', body: DemoRecord = {}, operationId: string = '', admit?: () => boolean,
    _completedAsAck: boolean = false): Promise<DemoRecord> {
    const request = parsePath(path), parts = request.parts, query = request.query;
    const verb = method.toUpperCase();
    if (!['GET', 'POST', 'PUT', 'PATCH', 'DELETE'].includes(verb)) throw new HttpFailure(405, 'demo_unsupported');
    if (query['manager'] && query['manager'] !== DEMO_MANAGER) throw new HttpFailure(404, 'demo_owner_not_found');
    if (body !== undefined && body !== null && (typeof body !== 'object' || Array.isArray(body))) throw new HttpFailure(400, 'demo_invalid_input');
    const encodedBody = JSON.stringify(body || {});
    if (!encodedBody || utf8Bytes(encodedBody) > MAX_BODY_BYTES) throw new HttpFailure(413, 'demo_payload_too_large');
    const input = Wire.record(JSON.parse(encodedBody) as Object);
    if (admit && !admit()) throw new HttpFailure(0, 'request_updated', false);

    const resource = parts[0];
    if (resource==='model-config') return this.modelConfig(parts,verb,input);
    if (resource === 'model-profiles') return this.modelProfilesRoute(parts, query, verb, input);
    if (resource === 'launchers') return this.launchersRoute(parts, query, verb, input);
    if (resource === 'assistant') return this.assistant(parts, query, verb, input, operationId);
    if (resource === 'push') return this.pushRoute(parts, verb, input);
    if (resource === 'managers') return this.managers(parts, verb);
    if (resource === 'workspaces') return this.workspacesRoute(parts, verb);
    if (resource === 'machines') return this.machinesRoute(parts, query, verb, input);
    if (resource === 'connectors') return this.connectorsRoute(parts, query, verb, input);
    if (resource === 'metrics') return this.allMetricsRoute(verb);
    if (resource === 'usage') return this.usageRoute(parts, query, verb);
    if (resource === 'agents') return this.agentsRoute(parts, verb, input);
    if (resource === 'sessions') return this.sessionsRoute(parts, verb, input, operationId);
    if (resource === 'interactions') return this.interactions(parts, verb, input);
    if (resource === 'pins' || resource === 'mutes') return this.preferences(resource, parts, verb, input);
    if (resource === 'todos') return this.todosRoute(parts, query, verb, input);
    if (resource === 'kb-search') return this.searchKnowledge(query, verb);
    if (resource === 'kb') return this.knowledgeRoute(parts, query, verb, input);
    if (resource === 'inbox') return this.inboxRoute(parts, verb, input, operationId);
    if (resource === 'messaging') return this.messaging(parts, query, verb, input, operationId);
    if (resource === 'lark') return this.legacyLark(parts, query, verb, input);
    if (resource === 'mail') return this.mail(parts, query, verb, input);
    throw new HttpFailure(404, 'demo_unsupported');
  }

  /** Binary uploads are intentionally unavailable in the local demo. */
  async upload(_path: string, _bytes: ArrayBuffer, _admit?: () => boolean): Promise<DemoRecord> {
    throw new HttpFailure(501, 'demo_unsupported');
  }

  close(): void { /* The demo never connects its inert transport. */ }

  private machineData(): DemoRecord {
    const repositories: DemoRecord[] = [demoRecord(['path', 'name'], ['/demo/ReleaseDesk', 'ReleaseDesk'])];
    const system: DemoRecord = demoRecord(['os', 'distro', 'name', 'version', 'cores', 'memory'],
      ['darwin', 'macos', 'macOS Sequoia', '15.6', 12, 38654705664]);
    return demoRecord(['id', 'manager', 'name', 'machine_id', 'platform', 'os', 'online', 'trust', 'pending', 'pending_confirm', 'directories', 'repos', 'system'],
      [DEMO_MACHINE, DEMO_MANAGER, 'My Mac', DEMO_MACHINE, 'darwin', 'macOS', true, 'personal', false, false,
        ['/demo/ReleaseDesk', '/demo/Notes'], repositories, system]);
  }

  private activeSessions(): DemoRecord[] { return this.sessionsData.filter((item: DemoRecord) => !Wire.bool(item, 'archived')); }

  private knowledgeEntry(kind: string, id: string, title: string, summary: string, content: string, tags: string[], extra: DemoRecord = {}): DemoRecord {
    const meta = cloneRecord(extra);
    meta['importance'] = 'P2'; meta['relevance'] = 75; meta['tags'] = tags.slice();
    return demoRecord(['id', 'kind', 'manager', 'title', 'name', 'summary', 'content', 'meta', 'tags', 'updated_at', 'related'],
      [id, kind, DEMO_MANAGER, title, title, summary, content, meta, tags.slice(), '2026-11-11T09:00:00Z', []]);
  }

  private item(role: string, text: string, clientId: string = ''): DemoRecord {
    this.messageSequence++;
    const item = demoRecord(['id', 'seq', 'role', 'kind', 'text', 'ts'],
      ['demo-item-' + this.messageSequence + '#0', this.messageSequence, role, 'text', textWithin(text, MAX_TEXT_BYTES), '2026-11-11T09:00:00Z']);
    if (clientId) item['client_msg_id'] = clientId;
    return item;
  }

  private thinkingItem(text: string): DemoRecord {
    this.messageSequence++;
    return demoRecord(['id', 'seq', 'role', 'kind', 'text', 'ts'],
      ['demo-item-' + this.messageSequence + '#0', this.messageSequence, 'assistant', 'thinking', textWithin(text, MAX_TEXT_BYTES), '2026-11-27T08:56:00Z']);
  }

  private toolUseItem(tool: string, useId: string, input: DemoRecord): DemoRecord {
    this.messageSequence++;
    return demoRecord(['id', 'seq', 'role', 'kind', 'tool', 'tool_name', 'tool_use_id', 'input', 'ts'],
      ['demo-item-' + this.messageSequence + '#0', this.messageSequence, 'assistant', 'tool_use', tool, tool, useId, cloneRecord(input), '2026-11-27T08:56:05Z']);
  }

  private toolResultItem(useId: string, text: string): DemoRecord {
    this.messageSequence++;
    return demoRecord(['id', 'seq', 'role', 'kind', 'tool_use_id', 'text', 'ts'],
      ['demo-item-' + this.messageSequence + '#0', this.messageSequence, 'user', 'tool_result', useId, textWithin(text, MAX_TEXT_BYTES), '2026-11-27T08:56:10Z']);
  }

  private dequeueSessionQueue(record: DemoRecord, machine: string, session: string, appendReply: boolean): number {
    const raw = record['queued'];
    if (!Array.isArray(raw) || raw.length === 0) {
      record['queued'] = [];
      record['queued_relayed'] = 0;
      return 0;
    }
    const items: DemoRecord[] = [];
    for (const entry of raw as Object[]) {
      const text = typeof entry === 'string'
        ? entry.trim()
        : (entry && typeof entry === 'object' ? Wire.text(entry as DemoRecord, 'text', Wire.text(entry as DemoRecord, 'body')).trim() : '');
      if (text) items.push(this.item('user', text));
    }
    if (items.length > 0) {
      if (appendReply) {
        const reply = 'Processed queued follow-ups in the local demo.';
        items.push(this.item('assistant', reply));
        record['last_text'] = reply;
      }
      this.appendTranscript(machine, session, items);
    }
    record['queued'] = [];
    record['queued_relayed'] = 0;
    return items.length;
  }

  private transcriptKey(machine: string, session: string): string { return JSON.stringify([machine, session]); }

  private appendTranscript(machine: string, session: string, items: DemoRecord[]): void {
    const key = this.transcriptKey(machine, session), current = this.transcripts.get(key) || [];
    const next = current.concat(items);
    let kept = next.slice(-MAX_TRANSCRIPT_ITEMS);
    while (kept.length > 2 && utf8Bytes(JSON.stringify(kept)) > 1024 * 1024) kept = kept.slice(2);
    this.transcripts.set(key, kept);
  }

  private appendChat(machine: string, session: string, text: string, clientId: string, editGroupId: string = ''): void {
    const target = this.findChat(machine, session);
    if (!target) throw new HttpFailure(404, 'demo_chat_not_found');
    const key = this.transcriptKey(machine, session);
    const current = this.transcripts.get(key) || [];
    if (current.some((item: DemoRecord) => Wire.text(item, 'client_msg_id') === clientId)) return;
    this.dequeueSessionQueue(target, machine, session, false);
    const userItem = this.item('user', text, clientId);
    const pendingEdit = this.pendingEditGroups.get(key);
    const resolvedGroupId = editGroupId || (pendingEdit ? Wire.text(pendingEdit, 'group_id') : '');
    if (resolvedGroupId) {
      const priorVersions = cloneRecords(this.demoGroupVersions.get(resolvedGroupId) || []).filter(
        (v: DemoRecord) => !Wire.bool(v, 'current'),
      );
      const nextIndex = priorVersions.length + 1;
      const currentVersion = demoRecord(
        ['version_index', 'current', 'item_id', 'preview'],
        [nextIndex, true, Wire.text(userItem, 'id'), text.slice(0, 120)],
      );
      const versions = priorVersions.concat([currentVersion]);
      this.demoGroupVersions.set(resolvedGroupId, cloneRecords(versions));
      const anchorId = pendingEdit ? Wire.text(pendingEdit, 'anchor_item_id') : (current.length > 0 ? Wire.text(current[current.length - 1], 'id') : '');
      userItem['branch_group'] = demoRecord(
        ['group_id', 'anchor_item_id', 'current_index', 'total', 'versions'],
        [resolvedGroupId, anchorId, nextIndex, versions.length, versions],
      );
      const replacedBranchId = pendingEdit ? Wire.text(pendingEdit, 'branch_id') : '';
      if (replacedBranchId && this.demoBranches.has(replacedBranchId)) {
        const storedBranch = this.demoBranches.get(replacedBranchId)!;
        storedBranch['superseded_by_item_id'] = Wire.text(userItem, 'id');
      }
      this.pendingEditGroups.delete(key);
      const tails = this.demoTailBranches.get(key) || [];
      if (tails.length > 0) {
        this.demoTailBranches.set(key, tails.filter((entry: DemoRecord) => Wire.text(entry, 'group_id') !== resolvedGroupId));
      }
    }
    this.transcriptHistory.set(key, 'demo-hist-' + session + '-' + (++this.counter));
    this.appendTranscript(machine, session, [userItem, this.item('assistant', 'Received in the local demo. No message was sent to a real agent or service.')]);
  }

  private chatTarget(row: ResourceRow): DemoRecord {
    if (!row || !['session', 'conversation'].includes(row.kind)) throw new HttpFailure(400, 'demo_chat_not_found');
    const machine = row.machine || Wire.text(row.data(), 'machine_id');
    const session = row.session || row.id || Wire.text(row.data(), 'session_id');
    if (!this.findChat(machine, session)) throw new HttpFailure(404, 'demo_chat_not_found');
    return demoRecord(['machine_id', 'session_id'], [machine, session]);
  }

  private findChat(machine: string, session: string): DemoRecord | undefined {
    if (machine !== DEMO_MACHINE || !session) return undefined;
    return this.sessionsData.concat(this.conversationsData).find((item: DemoRecord) =>
      Wire.text(item, 'machine_id') === machine && (Wire.text(item, 'session_id') || Wire.text(item, 'id')) === session);
  }

  private replaceChatRecord(previous: DemoRecord, next: DemoRecord): void {
    if (this.sessionsData.includes(previous)) this.sessionsData = this.sessionsData.map((item: DemoRecord) => item === previous ? next : item);
    else this.conversationsData = this.conversationsData.map((item: DemoRecord) => item === previous ? next : item);
  }

  private ensureRoom(rows: DemoRecord[]): void { if (rows.length >= MAX_DATA_ROWS) throw new HttpFailure(413, 'demo_limit_reached'); }

  private rememberOperation(id: string, result: DemoRecord): void {
    this.operationResults.set(id, cloneRecord(result)); this.operationOrder.push(id);
    while (this.operationOrder.length > MAX_CACHED_OPERATIONS) {
      const expired = this.operationOrder.shift() || '';
      if (expired && !this.operationOrder.includes(expired)) this.operationResults.delete(expired);
    }
  }

  private assistant(parts: string[], query: Record<string, string>, method: string, body: DemoRecord, _operationId: string): DemoRecord {
    if (parts.length === 2 && parts[1] === 'readiness' && method === 'GET') {
      const steps: DemoRecord[] = [
        demoRecord(['id', 'state', 'title'], ['machine', 'ok', 'My Mac is online']),
        demoRecord(['id', 'state', 'title'], ['claude', 'ok', 'Claude Code is ready'])
      ];
      const out = demoRecord(
        ['claude_works', 'machine', 'steps'],
        [true, demoRecord(['id', 'name'], [DEMO_MACHINE, 'My Mac']), steps]
      );
      if (query['probe'] === '1') {
        out['probe'] = demoRecord(['ok', 'model', 'answer', 'millis'], [true, 'claude-sonnet-4-5', 'OK', 310]);
      }
      return out;
    }
    if (parts.length === 2 && parts[1] === 'starred') {
      if (method === 'GET') {
        if (query['index'] === '1') {
          const refs = this.starredData.map((item: DemoRecord): DemoRecord => demoRecord(
            ['id', 'machine_id', 'session_id', 'item_id', 'conversation'],
            [Wire.text(item, 'id'), Wire.text(item, 'machine_id'), Wire.text(item, 'session_id'), Wire.text(item, 'item_id'), Wire.text(item, 'conversation')]
          ));
          return demoRecord(['refs', 'can_write'], [refs, true]);
        }
        return demoRecord(['stars', 'can_write'], [cloneRecords(this.starredData), true]);
      }
      if (method === 'POST') {
        const machine = nonEmpty(Wire.text(body, 'machine_id'), 200);
        const session = nonEmpty(Wire.text(body, 'session_id'), 200);
        const itemId = nonEmpty(Wire.text(body, 'item_id'), 512);
        const conversation = Wire.text(body, 'conversation');
        const role = Wire.text(body, 'role');
        if (!['assistant', 'agent'].includes(conversation) || !['user', 'assistant'].includes(role)) {
          throw new HttpFailure(400, 'demo_invalid_input');
        }
        const rawText = Wire.text(body, 'text').replace(/\u0000/g, '');
        if (!rawText.trim()) throw new HttpFailure(400, 'demo_invalid_input');
        const fp = Wire.text(body, 'source_fingerprint').toLowerCase();
        const existing = this.starredData.find((s: DemoRecord) =>
          Wire.text(s, 'machine_id') === machine &&
          Wire.text(s, 'session_id') === session &&
          Wire.text(s, 'item_id') === itemId &&
          Wire.text(s, 'conversation') === conversation &&
          Wire.text(s, 'source_fingerprint').toLowerCase() === fp
        );
        if (existing) return demoRecord(['star'], [cloneRecord(existing)]);
        this.ensureRoom(this.starredData);
        const scalars = Array.from(rawText);
        const clipped = scalars.length > 4000 ? scalars.slice(0, 4000).join('') : rawText;
        const omitted = Math.max(0, Wire.number(body, 'omitted_chars', 0)) + Math.max(0, scalars.length - 4000);
        const star = demoRecord(
          ['id', 'machine_id', 'session_id', 'item_id', 'conversation', 'role', 'title', 'speaker', 'written_at', 'starred_at', 'text'],
          ['demo-star-' + (++this.counter), machine, session, itemId, conversation, role,
            Wire.text(body, 'title').trim().slice(0, 200), Wire.text(body, 'speaker').trim().slice(0, 200),
            Wire.text(body, 'written_at') || '2026-11-27T09:05:00Z', '2026-11-27T09:10:00Z', clipped]
        );
        if (fp) star['source_fingerprint'] = fp;
        if (omitted > 0) star['omitted_chars'] = omitted;
        if (Wire.text(body, 'source_manager')) star['source_manager'] = Wire.text(body, 'source_manager');
        this.starredData.unshift(star);
        return demoRecord(['star'], [cloneRecord(star)]);
      }
    }
    if (parts.length === 3 && parts[1] === 'starred' && method === 'DELETE') {
      const targetId = parts[2];
      const idx = this.starredData.findIndex((item: DemoRecord) => Wire.text(item, 'id') === targetId);
      if (idx < 0) return demoRecord([], []);
      const removed = cloneRecord(this.starredData[idx]);
      this.starredData = this.starredData.filter((_: DemoRecord, i: number) => i !== idx);
      return demoRecord(['removed'], [removed]);
    }
    if (parts.length === 4 && parts[1] === 'rule-suggestions' && ['always', 'not-now'].includes(parts[3]) && method === 'POST') {
      const suggestionId = parts[2];
      if (!suggestionId || this.settledRuleSuggestions.has(suggestionId)) {
        throw new HttpFailure(404, 'rule_suggestion_gone');
      }
      this.settledRuleSuggestions.add(suggestionId);
      for (const req of this.interactionsData) {
        const inner = Wire.object(req, 'interaction');
        if (Wire.text(Wire.object(req, 'suggestion'), 'id') === suggestionId) {
          req['suggestion'] = demoRecord([], []);
        }
        if (Wire.text(Wire.object(inner, 'suggestion'), 'id') === suggestionId) {
          inner['suggestion'] = demoRecord([], []);
          req['interaction'] = inner;
        }
      }
      if (parts[3] === 'always') {
        return demoRecord(['kind', 'creates'], ['task_trust', 'tasks.trust']);
      }
      return demoRecord(['ok'], [true]);
    }
    if (parts.length===1 && method==='PUT') {
      const allowed = ['default_permission_mode', 'next_suggestions', 'memory_dreaming', 'owner_reply_approval', 'persistent_owner_action_cards', 'owner_reply_approval_phrases'];
      const keys = Object.keys(body);
      if (!keys.length || keys.some((k: string) => !allowed.includes(k))) {
        throw new HttpFailure(400, 'demo_invalid_input');
      }
      if (Wire.has(body, 'memory_dreaming')) {
        if (typeof body['memory_dreaming'] !== 'boolean') throw new HttpFailure(400, 'demo_invalid_input');
        this.memoryDreamingEnabled = body['memory_dreaming'] === true;
      }
      if (Wire.has(body, 'default_permission_mode')) {
        const mode=Wire.text(body,'default_permission_mode');
        if (!['default','acceptEdits','plan','auto','bypassPermissions'].includes(mode)) throw new HttpFailure(400,'demo_invalid_input');
        this.defaultChatPermission=mode;
      }
      if (Wire.has(body, 'next_suggestions')) {
        if (typeof body['next_suggestions'] !== 'boolean') throw new HttpFailure(400, 'demo_invalid_input');
        this.nextSuggestionsEnabled = body['next_suggestions'] === true;
        const mainConv = this.conversationsData.find((c: DemoRecord) => Wire.text(c, 'id') === this.mainId);
        if (mainConv) {
          mainConv['suggestions'] = this.nextSuggestionsEnabled
            ? [
              demoRecord(['text', 'risky'], ['Summarize open release blockers', false]),
              demoRecord(['text', 'risky'], ['Show recent token usage', false]),
              demoRecord(['text', 'risky'], ['Run git push origin main', true])
            ]
            : [];
        }
      }
      if (Wire.has(body, 'owner_reply_approval')) {
        if (typeof body['owner_reply_approval'] !== 'boolean') throw new HttpFailure(400, 'demo_invalid_input');
        this.ownerReplyApproval = body['owner_reply_approval'] === true;
      }
      if (Wire.has(body, 'persistent_owner_action_cards')) {
        if (typeof body['persistent_owner_action_cards'] !== 'boolean') throw new HttpFailure(400, 'demo_invalid_input');
        this.persistentOwnerActionCards = body['persistent_owner_action_cards'] === true;
      }
      if (Wire.has(body, 'owner_reply_approval_phrases')) {
        const rawPhrases = body['owner_reply_approval_phrases'];
        if (!Array.isArray(rawPhrases)) throw new HttpFailure(400, 'demo_invalid_input');
        const list: string[] = [];
        for (const item of rawPhrases as Object[]) {
          if (typeof item !== 'string') throw new HttpFailure(400, 'demo_invalid_input');
          list.push(item);
        }
        if (!demoValidApprovalPhrases(list)) throw new HttpFailure(400, 'demo_invalid_input');
        this.ownerReplyApprovalPhrases = list.slice();
      }
    }
    if (parts.length === 1 && (method === 'GET' || method==='PUT')) {
      const spaceSlug = (query['space'] || '').trim();
      const convs = spaceSlug
        ? this.conversationsData.filter((c: DemoRecord) => Wire.text(c, 'space') === spaceSlug)
        : this.conversationsData.filter((c: DemoRecord) => !Wire.text(c, 'space'));
      return demoRecord(
        ['main', 'machine_id', 'manager', 'default_permission_mode', 'next_suggestions', 'memory_dreaming', 'owner_reply_approval', 'persistent_owner_action_cards', 'owner_reply_approval_phrases', 'leaders', 'conversations'],
        [this.mainId, DEMO_MACHINE, DEMO_MANAGER, this.defaultChatPermission, this.nextSuggestionsEnabled, this.memoryDreamingEnabled, this.ownerReplyApproval, this.persistentOwnerActionCards, this.ownerReplyApprovalPhrases.slice(), this.leaderIds.slice(), cloneRecords(convs)]
      );
    }
    if (parts.length >= 2 && parts[1] === 'memory') {
      return this.demoMemoryRoute(parts, query, method, body);
    }
    if (parts.length >= 2 && parts[1] === 'urgent-call') {
      return this.demoUrgentCallRoute(parts, method, body);
    }
    if (parts.length === 2 && parts[1] === 'tracks') {
      if (method === 'GET') {
        return demoRecord(['tracks'], [cloneRecords(this.tracksData)]);
      }
      if (method === 'POST') {
        const slug = Wire.text(body, 'slug').trim();
        const title = nonEmpty(Wire.text(body, 'title'), 80);
        const kind = Wire.text(body, 'kind', 'space').trim() || 'space';
        const icon = Wire.text(body, 'icon', 'layers').trim() || 'layers';
        const description = Wire.text(body, 'description').trim();
        if (!demoValidSpaceSlug(slug)) throw new HttpFailure(400, 'demo_invalid_input');
        if (this.tracksData.some((t: DemoRecord) => Wire.text(t, 'slug') === slug)) throw new HttpFailure(409, 'track_exists');
        const cats = this.bodyStringArray(body, 'default_categories');
        const created = demoRecord(
          ['slug', 'kind', 'title', 'icon', 'description', 'default_categories', 'template', 'config', 'builtin', 'archived', 'revision'],
          [slug, kind, title, icon, description, cats, '', demoRecord(['schema', 'default_categories', 'sidebar'], [1, cats, demoRecord(['group', 'order', 'icon'], ['spaces', this.tracksData.length + 1, icon])]), false, false, 1]
        );
        this.tracksData.push(created);
        this.spaceMds.set(slug, demoRecord(
          ['content', 'digest', 'state'],
          ['# ' + title + '\n\n' + (description || '') + '\n\n<!-- persona:managed:state:begin -->\nNew space created.\n<!-- persona:managed:state:end -->\n', 'demo-space-md-' + slug + '-1', 'New space created.']
        ));
        return cloneRecord(created);
      }
    }
    if (parts.length === 3 && parts[1] === 'tracks' && method === 'PUT') {
      const slug = parts[2];
      const existing = this.tracksData.find((t: DemoRecord) => Wire.text(t, 'slug') === slug);
      if (!existing) throw new HttpFailure(404, 'track_not_found');
      if (Wire.bool(existing, 'builtin')) throw new HttpFailure(400, 'builtin_track');
      if (Wire.number(body, 'revision', -1) !== Wire.number(existing, 'revision', 0)) throw new HttpFailure(409, 'track_revision');
      if (Wire.has(body, 'archived')) existing['archived'] = Wire.bool(body, 'archived');
      if (Wire.has(body, 'title')) existing['title'] = nonEmpty(Wire.text(body, 'title'), 80);
      if (Wire.has(body, 'description')) existing['description'] = Wire.text(body, 'description').trim();
      if (Wire.has(body, 'icon')) existing['icon'] = Wire.text(body, 'icon').trim() || 'layers';
      existing['revision'] = Wire.number(existing, 'revision', 0) + 1;
      return cloneRecord(existing);
    }
    if (parts.length === 2 && parts[1] === 'track-kinds' && method === 'GET') {
      return demoRecord(['kinds'], [cloneRecords(this.trackKindsData)]);
    }
    if (parts.length === 4 && parts[1] === 'tracks' && parts[3] === 'space-md') {
      const slug = parts[2];
      const md = this.spaceMds.get(slug);
      if (!md) throw new HttpFailure(404, 'space_md_missing');
      if (method === 'GET') return cloneRecord(md);
      if (method === 'PUT') {
        const baseDigest = Wire.text(body, 'base_digest');
        const nextContent = Wire.text(body, 'content');
        if (baseDigest !== Wire.text(md, 'digest')) throw new HttpFailure(409, 'space_md_stale');
        if (!demoSameManagedBlocks(Wire.text(md, 'content'), nextContent)) throw new HttpFailure(400, 'space_md_managed');
        const nextMd = demoRecord(
          ['content', 'digest', 'state'],
          [nextContent, 'demo-space-md-' + slug + '-' + (++this.counter), Wire.text(md, 'state')]
        );
        this.spaceMds.set(slug, nextMd);
        return cloneRecord(nextMd);
      }
    }
    if (parts.length === 3 && parts[1] === 'directions' && parts[2] === 'tree' && method === 'GET') {
      return demoRecord(['directions'], [cloneRecords(this.directionsData)]);
    }
    if (parts.length === 3 && parts[1] === 'directions' && method === 'GET') {
      const dir = this.directionsData.find((d: DemoRecord) => Wire.text(d, 'id') === parts[2]);
      if (!dir) throw new HttpFailure(404, 'direction_not_found');
      return demoRecord(
        ['id', 'name', 'ended_at', 'sessions', 'sessions_unavailable'],
        [Wire.text(dir, 'id'), Wire.text(dir, 'name'), '', cloneRecords(Wire.rows(dir, 'sessions')), false]
      );
    }
    if (parts.length === 2 && parts[1] === 'standing-authorizations' && method === 'GET') {
      return demoRecord(['revision', 'authorizations'], [this.standingRevision, cloneRecords(this.standingData)]);
    }
    if (parts.length === 3 && parts[1] === 'standing-authorizations' && method === 'DELETE') {
      const targetId = parts[2];
      const exists = this.standingData.some((item: DemoRecord) => Wire.text(item, 'id') === targetId);
      if (exists) {
        this.standingData = this.standingData.filter((item: DemoRecord) => Wire.text(item, 'id') !== targetId);
        this.standingRevision++;
      }
      return demoRecord(['ok', 'revision'], [true, this.standingRevision]);
    }
    if (parts.length === 2 && parts[1] === 'search' && method === 'GET') {
      return this.searchAssistantConversations(query);
    }
    if (parts.length === 4 && parts[1] === 'directions' && (parts[3] === 'make' || parts[3] === 'end') && method === 'POST') {
      const id = parts[2];
      const conv = this.conversationsData.find((item: DemoRecord) => (Wire.text(item, 'session_id') || Wire.text(item, 'id')) === id);
      if (!conv) throw new HttpFailure(404, 'demo_chat_not_found');
      if (Wire.bool(conv, 'main')) throw new HttpFailure(400, 'cannot_pin_main');
      const next = this.leaderIds.filter((entry: string) => entry !== id);
      if (parts[3] === 'make') next.push(id);
      this.leaderIds = next;
      return demoRecord(['ok', 'leaders'], [true, this.leaderIds.slice()]);
    }
    if (parts.length === 4 && parts[1] === 'conversations' && parts[3] === 'always' && method === 'GET') {
      const id = parts[2];
      const conv = this.conversationsData.find((item: DemoRecord) => (Wire.text(item, 'session_id') || Wire.text(item, 'id')) === id);
      if (!conv) throw new HttpFailure(404, 'demo_chat_not_found');
      return demoRecord(['grants'], [cloneRecords(this.alwaysGrantsByConversation.get(id) || [])]);
    }
    if (parts.length === 5 && parts[1] === 'conversations' && parts[3] === 'always' && method === 'DELETE') {
      const id = parts[2], keyHash = parts[4];
      const conv = this.conversationsData.find((item: DemoRecord) => (Wire.text(item, 'session_id') || Wire.text(item, 'id')) === id);
      if (!conv) throw new HttpFailure(404, 'demo_chat_not_found');
      const current = this.alwaysGrantsByConversation.get(id) || [];
      this.alwaysGrantsByConversation.set(id, current.filter((item: DemoRecord) => Wire.text(item, 'key_hash') !== keyHash));
      return demoRecord(['ok', 'restart_required'], [true, false]);
    }
    if (parts.length === 2 && parts[1] === 'conversations' && method === 'POST') {
      if (Wire.bool(body, 'main')) {
        const main = this.conversationsData.find((item: DemoRecord) => Wire.bool(item, 'main'));
        if (!main) throw new HttpFailure(404, 'demo_chat_not_found');
        return demoRecord(['session'], [cloneRecord(main)]);
      }
      this.ensureRoom(this.conversationsData);
      const id = 'demo-conversation-' + (++this.counter);
      const mode=Wire.text(body,'permission_mode',this.defaultChatPermission);
      if (!['default','acceptEdits','plan','auto','bypassPermissions'].includes(mode)) throw new HttpFailure(400,'demo_invalid_input');
      const convCaps = demoRecord(['read', 'send', 'rewind', 'edit_in_place', 'rewind_code'], [true, true, true, true, false]);
      const conversation = demoRecord(['id', 'session_id', 'machine_id', 'manager', 'title', 'main', 'kind', 'archived', 'can_fork', 'assistant', 'capabilities', 'permission_mode', 'updated_at'],
        [id, id, DEMO_MACHINE, DEMO_MANAGER, 'New conversation', false, 'recent', false, true, true, convCaps, mode, '2026-11-27T09:10:00Z']);
      this.conversationsData.push(conversation); this.transcripts.set(this.transcriptKey(DEMO_MACHINE, id), []);
      return demoRecord(['session'], [cloneRecord(conversation)]);
    }
    if (parts.length === 4 && parts[1] === 'conversations' && (parts[3] === 'archive' || parts[3] === 'unarchive') && method === 'POST') {
      const conv = this.conversationsData.find((item: DemoRecord) => (Wire.text(item, 'session_id') || Wire.text(item, 'id')) === parts[2]);
      if (!conv) throw new HttpFailure(404, 'demo_chat_not_found');
      if (Wire.bool(conv, 'main')) throw new HttpFailure(400, 'cannot_archive_main');
      const archived = parts[3] === 'archive';
      conv['archived'] = archived;
      conv['updated_at'] = '2026-11-27T09:10:00Z';
      return demoRecord(['ok', 'archived'], [true, archived]);
    }
    if (parts.length === 4 && parts[1] === 'conversations' && parts[3] === 'topics') {
      const convId = parts[2];
      if (!this.findChat(DEMO_MACHINE, convId)) throw new HttpFailure(404, 'conversation_topics_not_found');
      return this.demoTopicsRead(convId, method);
    }
    if (parts.length === 5 && parts[1] === 'conversations' && parts[3] === 'topics' && parts[4] === 'refresh' && method === 'POST') {
      const convId = parts[2];
      if (!this.findChat(DEMO_MACHINE, convId)) throw new HttpFailure(404, 'conversation_topics_not_found');
      const board = this.conversationTopicsData.get(convId);
      if (board) {
        board['freshness'] = 'fresh';
        board['updated_at'] = new Date().toISOString();
      }
      return demoRecord(['ok'], [true]);
    }
    if (parts.length === 5 && parts[1] === 'conversations' && parts[3] === 'topics' && parts[4] === 'items' && method === 'POST') {
      return this.demoAddTopic(parts[2], body);
    }
    if (parts.length === 6 && parts[1] === 'conversations' && parts[3] === 'topics' && parts[4] === 'items' && method === 'PATCH') {
      return this.demoPatchTopic(parts[2], parts[5], body);
    }
    if (parts.length === 6 && parts[1] === 'conversations' && parts[4] === 'branches' && method === 'GET') {
      const machine = parts[2], convId = parts[3], branchId = parts[5];
      if (!this.findChat(machine, convId)) throw new HttpFailure(404, 'branch_unavailable');
      const branch = this.demoBranches.get(branchId);
      if (!branch) throw new HttpFailure(404, 'branch_unavailable');
      return cloneRecord(branch);
    }
    if (parts.length === 4 && parts[1] === 'conversations' && parts[3] === 'feed' && method === 'GET') {
      if (!this.findChat(DEMO_MACHINE, parts[2])) throw new HttpFailure(404, 'demo_chat_not_found');
      if (parts[2] === this.mainId) {
        const emptyItems: DemoRecord[] = [];
        const emptyPlans: DemoRecord = {};
        const taskCards: DemoRecord[] = [
          demoRecord(['id', 'todo_id', 'state', 'at'], ['demo-card-release', 'demo-todo-release', 'needs_you', '2026-11-27T08:50:00Z']),
          demoRecord(['id', 'todo_id', 'state', 'at'], ['demo-card-docs', 'demo-todo-docs', 'working', '2026-11-27T08:55:00Z'])
        ];
        const viewActionsKeys: string[] = [];
        const viewActionsValues: Object[] = [];
        this.demoViewActions.forEach((record: DemoRecord, key: string) => {
          viewActionsKeys.push(key);
          viewActionsValues.push(cloneRecord(record));
        });
        const viewActionsObj = Wire.payload(viewActionsKeys, viewActionsValues);
        const emptyViews: DemoRecord = {};
        const viewBlocks: string[] = this.demoMainHtmlBlockKey ? [this.demoMainHtmlBlockKey] : [];
        const feedValues: Object[] = [emptyItems, emptyPlans, taskCards, emptyViews, viewActionsObj, viewBlocks];
        return demoRecord(
          ['items', 'plans', 'task_cards', 'views', 'view_actions', 'view_blocks'],
          feedValues
        );
      }
      return demoRecord(['items'], [[]]);
    }
    if (parts.length === 6 && parts[1] === 'conversations' && parts[3] === 'views' && parts[5] === 'html-actions' && method === 'POST') {
      return this.demoHandleHTMLAction(parts[2], parts[4], query, body);
    }
    if (parts.length === 6 && parts[1] === 'conversations' && parts[3] === 'views' && parts[5] === 'actions' && method === 'POST') {
      return this.demoHandleViewAction(parts[2], parts[4], query, body);
    }
    throw new HttpFailure(404, 'demo_unsupported');
  }

  private demoHandleHTMLAction(convId: string, viewKey: string, query: Record<string, string>, body: DemoRecord): DemoRecord {
    const manager = query['manager'] || '';
    if (manager && manager !== DEMO_MANAGER) throw new HttpFailure(404, 'demo_chat_not_found');
    if (!this.findChat(DEMO_MACHINE, convId)) throw new HttpFailure(404, 'demo_chat_not_found');
    if (!this.demoMainHtmlBlockKey || viewKey !== this.demoMainHtmlBlockKey) {
      throw new HttpFailure(404, 'assistant_view_unavailable');
    }
    if (!Wire.bool(body, 'confirmed')) throw new HttpFailure(400, 'bad_request');
    const expectedVersion = Wire.number(body, 'expected_version', 0);
    if (expectedVersion !== 1) throw new HttpFailure(409, 'view_changed');
    const componentKey = Wire.text(body, 'component_key');
    if (componentKey !== 'release_scorecard') throw new HttpFailure(400, 'bad_request');
    const kind = Wire.text(body, 'kind');
    if (kind === 'open') {
      const targetUrl = Wire.text(body, 'url');
      if (!targetUrl || (!targetUrl.startsWith('https://') && !targetUrl.startsWith('persona://'))) {
        throw new HttpFailure(400, 'bad_request');
      }
      return demoRecord(['open', 'version'], [targetUrl, 1]);
    }
    if (kind === 'reply') {
      const replyText = Wire.text(body, 'text').trim();
      const clientMsgId = Wire.text(body, 'client_msg_id');
      if (!replyText || !clientMsgId) throw new HttpFailure(400, 'bad_request');
      const existing = this.demoViewActions.get(viewKey);
      if (existing) {
        if (
          Wire.text(existing, 'kind') === 'html' &&
          Wire.text(existing, 'client_msg_id') === clientMsgId &&
          Wire.text(existing, 'text') === replyText &&
          Wire.text(existing, 'action') === componentKey
        ) {
          return demoRecord(['action'], [cloneRecord(existing)]);
        }
        throw new HttpFailure(409, 'already_answered');
      }
      const emptyValues: DemoRecord = {};
      const actionValues: Object[] = [
        viewKey, componentKey, Wire.text(body, 'page'), clientMsgId, emptyValues, 1, 'sent', 1, 'html', replyText
      ];
      const actionRecord = demoRecord(
        ['key', 'action', 'page', 'client_msg_id', 'values', 'revision', 'status', 'version', 'kind', 'text'],
        actionValues
      );
      this.demoViewActions.set(viewKey, actionRecord);
      this.appendTranscript(DEMO_MACHINE, convId, [
        this.item('user', replyText),
        this.item('assistant', 'Recorded card selection locally in the demo: "' + replyText + '".')
      ]);
      return demoRecord(['action'], [cloneRecord(actionRecord)]);
    }
    throw new HttpFailure(400, 'bad_request');
  }

  private demoHandleViewAction(convId: string, viewKey: string, query: Record<string, string>, body: DemoRecord): DemoRecord {
    const manager = query['manager'] || '';
    if (manager && manager !== DEMO_MANAGER) throw new HttpFailure(404, 'demo_chat_not_found');
    if (!this.findChat(DEMO_MACHINE, convId)) throw new HttpFailure(404, 'demo_chat_not_found');
    if (!this.demoMainHtmlBlockKey || viewKey !== this.demoMainHtmlBlockKey) {
      throw new HttpFailure(404, 'assistant_view_unavailable');
    }
    const expectedVersion = Wire.number(body, 'expected_version', 1);
    if (expectedVersion !== 1) throw new HttpFailure(409, 'view_changed');
    const actionId = Wire.text(body, 'action');
    const clientMsgId = Wire.text(body, 'client_msg_id');
    if (!actionId || !clientMsgId) throw new HttpFailure(400, 'bad_request');
    const existing = this.demoViewActions.get(viewKey);
    if (existing) {
      if (Wire.text(existing, 'client_msg_id') === clientMsgId && Wire.text(existing, 'action') === actionId) {
        return demoRecord(['action'], [cloneRecord(existing)]);
      }
      throw new HttpFailure(409, 'already_answered');
    }
    const values = Wire.object(body, 'values');
    const actionRecord = demoRecord(
      ['key', 'action', 'page', 'client_msg_id', 'values', 'revision', 'status', 'version', 'kind'],
      [viewKey, actionId, Wire.text(body, 'page'), clientMsgId, cloneRecord(values), 1, 'sent', 1, 'action']
    );
    this.demoViewActions.set(viewKey, actionRecord);
    return demoRecord(['action'], [cloneRecord(actionRecord)]);
  }

  private demoMemoryRoute(parts: string[], query: Record<string, string>, method: string, body: DemoRecord): DemoRecord {
    if (parts.length === 2 && method === 'GET') {
      const cards = query['view'] === 'cards';
      const files = this.memoryFilesData.map((item: DemoRecord): DemoRecord =>
        cards ? cloneRecord(item) : omitFields(item, ['card'])
      );
      return demoRecord(['files'], [files]);
    }
    if (parts.length !== 3) throw new HttpFailure(404, 'demo_unsupported');
    const name = parts[2];
    if (!/^[A-Za-z0-9][A-Za-z0-9._-]{0,100}\.md$/.test(name)) {
      throw new HttpFailure(400, 'demo_invalid_input');
    }
    const nowIso = new Date().toISOString();
    if (method === 'PUT') {
      if (typeof body['content'] !== 'string') throw new HttpFailure(400, 'demo_invalid_input');
      const content = textWithin(Wire.text(body, 'content'), MAX_TEXT_BYTES);
      const existing = this.memoryFilesData.find((f: DemoRecord) => Wire.text(f, 'name') === name);
      if (existing) {
        existing['content'] = content;
        existing['updated_at'] = nowIso;
        if (name !== 'MEMORY.md') {
          const prevCard = Wire.object(existing, 'card');
          existing['card'] = demoRecord(
            ['title', 'category', 'description', 'body', 'revision', 'edit_metadata'],
            [
              Wire.text(prevCard, 'title', name.replace(/\.md$/, '').replace(/[-_]+/g, ' ')),
              Wire.text(prevCard, 'category'),
              Wire.text(prevCard, 'description'),
              content.trim(),
              'demo-mem-rev-' + String(++this.memoryCardSeq),
              name !== 'dreaming.md'
            ]
          );
        }
      } else {
        const stem = name.replace(/\.md$/, '').replace(/[-_]+/g, ' ');
        const created = demoRecord(['name', 'content', 'updated_at'], [name, content, nowIso]);
        if (name !== 'MEMORY.md') {
          created['card'] = demoRecord(
            ['title', 'category', 'description', 'body', 'revision', 'edit_metadata'],
            [stem, '', '', content.trim(), 'demo-mem-rev-' + String(++this.memoryCardSeq), true]
          );
        }
        this.memoryFilesData.push(created);
      }
      return demoRecord(['ok'], [true]);
    }
    if (method === 'PATCH') {
      if (name === 'MEMORY.md') throw new HttpFailure(400, 'memory_edit_invalid');
      const existing = this.memoryFilesData.find((f: DemoRecord) => Wire.text(f, 'name') === name);
      if (!existing) throw new HttpFailure(404, 'not_found');
      const card = Wire.object(existing, 'card');
      const revision = Wire.text(body, 'revision').trim();
      if (!revision) throw new HttpFailure(400, 'memory_edit_invalid');
      if (revision !== Wire.text(card, 'revision')) throw new HttpFailure(409, 'memory_edit_conflict');
      const editMeta = Wire.bool(card, 'edit_metadata');
      let title = Wire.text(card, 'title');
      let category = Wire.text(card, 'category');
      let nextBody = Wire.text(card, 'body');
      if (Wire.has(body, 'title')) {
        if (!editMeta || typeof body['title'] !== 'string' || !Wire.text(body, 'title').trim()) {
          throw new HttpFailure(400, 'memory_edit_invalid');
        }
        title = Wire.text(body, 'title').trim();
      }
      if (Wire.has(body, 'category')) {
        if (!editMeta || typeof body['category'] !== 'string') throw new HttpFailure(400, 'memory_edit_invalid');
        category = Wire.text(body, 'category').trim();
      }
      if (Wire.has(body, 'body')) {
        if (typeof body['body'] !== 'string') throw new HttpFailure(400, 'memory_edit_invalid');
        nextBody = textWithin(Wire.text(body, 'body'), MAX_TEXT_BYTES);
      }
      const nextRev = 'demo-mem-rev-' + String(++this.memoryCardSeq);
      existing['card'] = demoRecord(
        ['title', 'category', 'description', 'body', 'revision', 'edit_metadata'],
        [title, category, Wire.text(card, 'description'), nextBody, nextRev, editMeta]
      );
      existing['content'] = '---\ntitle: ' + title + (category ? '\ntype: ' + category : '') + '\n---\n\n' + nextBody + '\n';
      existing['updated_at'] = nowIso;
      return cloneRecord(existing);
    }
    if (method === 'DELETE') {
      if (name === 'MEMORY.md') throw new HttpFailure(400, 'demo_invalid_input');
      const idx = this.memoryFilesData.findIndex((f: DemoRecord) => Wire.text(f, 'name') === name);
      if (idx < 0) throw new HttpFailure(404, 'not_found');
      this.memoryFilesData = this.memoryFilesData.filter((_: DemoRecord, i: number) => i !== idx);
      return demoRecord(['ok'], [true]);
    }
    throw new HttpFailure(405, 'demo_unsupported');
  }

  private demoUrgentCallRoute(parts: string[], method: string, body: DemoRecord): DemoRecord {
    const builtins = ['money_loss', 'harm', 'agent_disaster'];
    if (parts.length === 3 && parts[2] === 'test' && method === 'POST') {
      const call = demoRecord(['id', 'title', 'state'], ['demo-urgent-test-' + (++this.counter), 'Test Urgent Call', 'ringing']);
      return demoRecord(['call', 'devices', 'reason'], [call, 1, '']);
    }
    if (parts.length !== 2) throw new HttpFailure(404, 'demo_unsupported');
    if (method === 'GET') {
      return demoRecord(['settings', 'builtin', 'today', 'can_write'], [cloneRecord(this.urgentCallSettingsData), builtins, 0, true]);
    }
    if (method === 'PUT') {
      const cap = Wire.has(body, 'daily_cap') ? Number(body['daily_cap']) : 3;
      const retry = Wire.has(body, 'retry_minutes') ? Number(body['retry_minutes']) : 3;
      if (!Number.isInteger(cap) || cap < 1 || cap > 10 || !Number.isInteger(retry) || retry < 1 || retry > 30) {
        throw new HttpFailure(400, 'urgent_call_invalid');
      }
      const rawQuiet = body['quiet'];
      let quietVal: Object = Wire.parse('{"v":null}')['v'];
      if (rawQuiet !== undefined && rawQuiet !== null) {
        if (typeof rawQuiet !== 'object' || Array.isArray(rawQuiet)) throw new HttpFailure(400, 'urgent_call_invalid');
        const qRec = Wire.record(rawQuiet);
        const start = Wire.text(qRec, 'start').trim();
        const end = Wire.text(qRec, 'end').trim();
        const hhmm = /^([01]\d|2[0-3]):[0-5]\d$/;
        if (!hhmm.test(start) || !hhmm.test(end) || start === end) throw new HttpFailure(400, 'urgent_call_invalid');
        quietVal = demoRecord(['start', 'end'], [start, end]);
      }
      const rawRules = body['rules'];
      if (!Array.isArray(rawRules) || rawRules.length > 20) throw new HttpFailure(400, 'urgent_call_invalid');
      const seen = new Set<string>();
      const rules: DemoRecord[] = [];
      for (const item of rawRules as Object[]) {
        if (!item || typeof item !== 'object' || Array.isArray(item)) throw new HttpFailure(400, 'urgent_call_invalid');
        const rRec = Wire.record(item);
        const id = Wire.text(rRec, 'id').trim();
        const text = Wire.text(rRec, 'text').trim().replace(/\s+/g, ' ');
        const isBuiltin = builtins.includes(id);
        if (!id || id.length > 40 || seen.has(id) || Array.from(text).length > 200 || (!isBuiltin && !text)) {
          throw new HttpFailure(400, 'urgent_call_invalid');
        }
        seen.add(id);
        const row: DemoRecord = demoRecord(['id', 'builtin'], [id, isBuiltin]);
        if (text) row['text'] = text;
        rules.push(row);
      }
      const ringComputers = typeof body['ring_computers'] === 'boolean'
        ? body['ring_computers'] === true
        : Wire.bool(this.urgentCallSettingsData, 'ring_computers', true);
      this.urgentCallSettingsData = demoRecord(
        ['enabled', 'rules', 'daily_cap', 'quiet', 'retry_minutes', 'ring_computers'],
        [body['enabled'] === true, rules, cap, quietVal, retry, ringComputers]
      );
      return demoRecord(['settings', 'builtin', 'today', 'can_write'], [cloneRecord(this.urgentCallSettingsData), builtins, 0, true]);
    }
    throw new HttpFailure(405, 'demo_unsupported');
  }

  private searchAssistantConversations(query: Record<string, string>): DemoRecord {
    const rawQ = (query['q'] || '').trim();
    if (!rawQ) return demoRecord(['results', 'partial'], [[], false]);
    const needle = rawQ.toLowerCase();
    const limitRaw = Number(query['limit'] || '30');
    const limit = Number.isFinite(limitRaw) && limitRaw > 0 ? Math.min(100, Math.floor(limitRaw)) : 30;
    const results: DemoRecord[] = [];
    for (const conv of this.conversationsData) {
      const sid = Wire.text(conv, 'session_id') || Wire.text(conv, 'id');
      const machineId = Wire.text(conv, 'machine_id', DEMO_MACHINE);
      const title = Wire.text(conv, 'title');
      const archived = Wire.bool(conv, 'archived');
      const items = this.transcripts.get(this.transcriptKey(machineId, sid)) || [];
      const hits: DemoRecord[] = [];
      for (let i = items.length - 1; i >= 0; i--) {
        const item = items[i];
        const text = Wire.text(item, 'text').replace(/\r\n?|\n/g, ' ');
        const at = text.toLowerCase().indexOf(needle);
        if (at < 0) continue;
        const winStart = Math.max(0, at - 36);
        const winEnd = Math.min(text.length, at + rawQ.length + 84);
        const prefix = winStart > 0 ? '…' : '';
        const snippet = prefix + text.slice(winStart, winEnd) + (winEnd < text.length ? '…' : '');
        const matchStart = at - winStart + prefix.length;
        hits.push(demoRecord(
          ['item_id', 'seq', 'role', 'snippet', 'ranges'],
          [Wire.text(item, 'id'), Wire.number(item, 'seq', i + 1), Wire.text(item, 'role', 'assistant'), snippet,
            [[matchStart, matchStart + rawQ.length]]]
        ));
        if (hits.length >= 3) break;
      }
      const titleMatch = title.toLowerCase().includes(needle);
      if (hits.length > 0 || titleMatch) {
        results.push(demoRecord(
          ['session_id', 'machine_id', 'title', 'archived', 'title_match', 'hits'],
          [sid, machineId, title, archived, hits.length === 0 && titleMatch, hits]
        ));
      }
      if (results.length >= limit) break;
    }
    return demoRecord(['results', 'partial'], [results, false]);
  }

  private modelConfig(parts:string[],method:string,body:DemoRecord):DemoRecord {
    const fields=['provider','model','effort','permission_mode'];
    const provider=demoRecord(['id','name','kind','agent'],['launcher.demo','Demo Agent','launcher','claude']);
    const effective=demoRecord(['provider','model','permission_mode'],['launcher.demo','demo-model','default']);
    if (parts[1]==='providers' && parts[2]==='launcher.demo' && parts[3]==='models' && method==='GET')
      return demoRecord(['models'],[[demoRecord(['id','name'],['demo-model','Demo Model'])]]);
    if (parts[1]==='purposes' && parts[2]==='inbox.agent' && method==='PATCH') {
      if (Wire.number(body,'revision',-1)!==this.inboxModelRevision) throw new HttpFailure(409,'request_updated');
      for (const key of Object.keys(body)) {
        if (key!=='revision' && (!fields.includes(key) || body[key]!==null && typeof body[key]!=='string')) throw new HttpFailure(400,'demo_invalid_input');
        if (key==='permission_mode' && body[key]!==null && !['default','acceptEdits','auto','bypassPermissions'].includes(Wire.text(body,key))) throw new HttpFailure(400,'demo_invalid_input');
      }
      const next:DemoRecord={};
      for (const key of fields) {
        const value=Wire.has(body,key) ? body[key] : this.inboxModelBinding[key];
        if (typeof value==='string') next[key]=value;
      }
      this.inboxModelBinding=next;this.inboxModelRevision++;
    } else if (method!=='GET') throw new HttpFailure(404,'demo_unsupported');
    const noOverrides:DemoRecord={};
    const uses:DemoRecord[]=[demoRecord(['id','name'],['inbox.agent','Inbox AI twin'])];
    const parent=demoRecord(['id','category_id','name','kind','override','effective','revision','fields','uses'],
      ['agent.new','agent.new','Agents','launcher',noOverrides,effective,0,new Array<string>(),uses]);
    const live=cloneRecord(effective);for (const key of Object.keys(this.inboxModelBinding)) live[key]=this.inboxModelBinding[key];
    const twin=demoRecord(['id','category_id','parent','name','kind','override','effective','revision','fields'],
      ['inbox.agent','agent.new','agent.new','Inbox AI twin','launcher',cloneRecord(this.inboxModelBinding),live,this.inboxModelRevision,fields]);
    if (parts.length===1) return demoRecord(['purposes','providers'],[[parent,twin],[provider]]);
    if (parts.length===3 && parts[1]==='purposes' && ['agent.new','inbox.agent'].includes(parts[2]))
      return demoRecord(['purpose','providers'],[parts[2]==='inbox.agent' ? twin : parent,[provider]]);
    throw new HttpFailure(404,'demo_unsupported');
  }

  private workspacesRoute(parts: string[], method: string): DemoRecord {
    if (parts.length !== 1 || method !== 'GET') throw new HttpFailure(404, 'demo_unsupported');
    const rows: DemoRecord[] = [
      demoRecord(['id', 'title', 'machine_id', 'cwd', 'branch', 'available'],
        ['demo-ws-releasedesk', 'ReleaseDesk', DEMO_MACHINE, '/demo/ReleaseDesk', 'main', true]),
      demoRecord(['id', 'title', 'machine_id', 'cwd', 'branch', 'available'],
        ['demo-ws-notes', 'Notes', DEMO_MACHINE, '/demo/Notes', 'main', true])
    ];
    return demoRecord(['workspaces'], [rows]);
  }

  private managers(parts: string[], method: string): DemoRecord {
    if (parts.length !== 1 || method !== 'GET') throw new HttpFailure(404, 'demo_unsupported');
    const rows: DemoRecord[] = [demoRecord(['id', 'name', 'default'], [DEMO_MANAGER, 'Local demo', true])];
    return demoRecord(['default', 'managers'], [DEMO_MANAGER, rows]);
  }

  private machinesRoute(parts: string[], query: Record<string, string>, method: string, body: DemoRecord): DemoRecord {
    if (parts.length === 1 && method === 'GET') return demoRecord(['machines'], [[this.machineData()]]);
    if (parts.length === 5 && parts[1] === DEMO_MACHINE && parts[2] === 'launchers' && parts[4] === 'models' && method === 'GET') {
      const names = parts[3] === 'claude' ? ['sonnet','opus'] : parts[3] === 'codex' ? ['codex-demo'] : [];
      return demoRecord(['agent','models'], [parts[3], names.map(id => demoRecord(['id','name'],[id,id]))]);
    }
    if (parts.length === 3 && parts[1] === DEMO_MACHINE && parts[2] === 'launchers' && method === 'GET') {
      return demoRecord(['launchers'], [['claude', 'codex', 'gemini'].map(name => demoRecord(['name','agent_type','prompt_optional'],[name,name,true]))]);
    }
    if (parts.length >= 2 && parts[1] === DEMO_MACHINE && method === 'GET') {
      if (parts.length === 2) return demoRecord(['machine'], [this.machineData()]);
      if (parts.length === 3 && parts[2] === 'metrics') return demoRecord(['metrics'], [this.demoMachineMetrics(query['range'] || '1h')]);
      if (parts.length === 3 && parts[2] === 'fs') return this.demoDirectory(query['path'] || '/demo/ReleaseDesk');
      if (parts.length === 4 && parts[2] === 'fs' && parts[3] === 'find') {
        return demoRecord(
          ['files', 'truncated'],
          [[
            'README.md',
            'CHANGELOG.md',
            'package.json',
            'metrics.csv',
            'benchmarks.tsv',
            'release-analysis.ipynb',
            'release-report.html',
            'report.css',
            'diagram.svg',
            'release-chime.wav',
            'preview-card.png',
            'src/release.ts',
            'tests/release.test.ts'
          ], false]
        );
      }
      if (parts.length === 3 && parts[2] === 'file') return this.demoFileRead(query['path'] || '');
      if (parts.length === 3 && parts[2] === 'stat') return this.demoFileStat(query['path'] || '');
      if (parts.length === 4 && parts[2] === 'git' && parts[3] === 'status') return this.demoGitStatus();
      if (parts.length === 4 && parts[2] === 'git' && parts[3] === 'diff') return this.demoGitDiff(query['path'] || '');
      if (parts.length === 4 && parts[2] === 'storage' && parts[3] === 'usage') return this.demoStorageUsage(query['path'] || '', query['rescan'] === '1');
    }
    if (parts.length === 3 && parts[1] === DEMO_MACHINE && parts[2] === 'spaces' && method === 'GET') {
      throw new HttpFailure(404, 'demo_unsupported');
    }
    if (parts.length === 4 && parts[1] === DEMO_MACHINE && parts[2] === 'spaces' && parts[3] === 'close' && method === 'POST') {
      return this.demoCloseSpace(body);
    }
    if (parts.length === 4 && parts[1] === DEMO_MACHINE && parts[2] === 'files' && parts[3] === 'chmod' && method === 'POST') {
      const targetPath = Wire.text(body, 'path');
      const nextMode = Wire.number(body, 'mode', -1);
      if (!targetPath || !safePath(targetPath) || !Number.isInteger(nextMode) || nextMode < 0 || nextMode > 0o777) {
        throw new HttpFailure(400, 'demo_invalid_input');
      }
      const cleanMode = nextMode & 0o777;
      this.fileModes.set(targetPath, cleanMode);
      return demoRecord(['path', 'mode'], [targetPath, cleanMode]);
    }
    throw new HttpFailure(404, 'demo_unsupported');
  }

  private pushRoute(parts: string[], method: string, body: DemoRecord): DemoRecord {
    if (parts.length === 2 && parts[1] === 'ln-mode') {
      if (method === 'GET') return demoRecord(['enabled'], [this.lnModeEnabled]);
      if (method === 'PUT') {
        if (typeof body['enabled'] !== 'boolean') throw new HttpFailure(400, 'demo_invalid_input');
        this.lnModeEnabled = body['enabled'] === true;
        return demoRecord(['enabled'], [this.lnModeEnabled]);
      }
    }
    if (parts.length === 2 && parts[1] === 'intercepts' && method === 'GET') {
      return demoRecord(['intercepts'], [cloneRecords(this.pushInterceptsData)]);
    }
    throw new HttpFailure(404, 'demo_unsupported');
  }

  private demoStorageUsage(requestedPath: string, rescan: boolean): DemoRecord {
    const clean = (requestedPath || '').trim();
    const gb = 1024 * 1024 * 1024;
    const mb = 1024 * 1024;
    const node = (
      id: string,
      name: string,
      path: string,
      display: string,
      kind: string,
      key: string,
      category: string,
      bytes: number,
      hasChildren: boolean,
      children: DemoRecord[]
    ): DemoRecord => demoRecord(
      ['id', 'name', 'path', 'display', 'kind', 'key', 'category', 'bytes', 'has_children', 'partial', 'children', 'can_trash', 'can_offload'],
      [id, name, path, display, kind, key, category, bytes, hasChildren, false, children, false, false]
    );
    const home = '/demo/home';
    const volume = demoRecord(['mount', 'total_bytes', 'used_bytes', 'free_bytes'], ['/', 1000 * gb, 412 * gb, 588 * gb]);
    const projectsChildren: DemoRecord[] = [
      node('/demo/home/Projects/persona', 'persona', '/demo/home/Projects/persona', '~/Projects/persona', 'dir', '', 'personal', 36 * gb, false, []),
      node('/demo/home/Projects/releasedesk', 'releasedesk', '/demo/home/Projects/releasedesk', '~/Projects/releasedesk', 'dir', '', 'personal', 18 * gb, false, []),
      node('/demo/home/Projects/archive.tar.gz', 'archive.tar.gz', '/demo/home/Projects/archive.tar.gz', '~/Projects/archive.tar.gz', 'file', '', 'personal', 4 * gb, false, [])
    ];
    const cacheChildren: DemoRecord[] = [
      node('/demo/home/Library/Caches/hvigor', 'hvigor', '/demo/home/Library/Caches/hvigor', '~/Library/Caches/hvigor', 'dir', '', 'cache', 14 * gb, false, []),
      node('/demo/home/Library/Caches/cargo', 'cargo', '/demo/home/Library/Caches/cargo', '~/Library/Caches/cargo', 'dir', '', 'cache', 9 * gb, false, []),
      node('/demo/home/Library/Caches/swiftpm', 'swiftpm', '/demo/home/Library/Caches/swiftpm', '~/Library/Caches/swiftpm', 'dir', '', 'cache', 420 * mb, false, [])
    ];
    const homeChildren: DemoRecord[] = [
      node('/demo/home/Projects', 'Projects', '/demo/home/Projects', '~/Projects', 'dir', '', 'personal', 58 * gb, true, projectsChildren),
      node('/demo/home/Library/Caches', 'Library/Caches', '/demo/home/Library/Caches', '~/Library/Caches', 'dir', '', 'cache', 24 * gb, true, cacheChildren),
      node('/demo/home/Downloads', 'Downloads', '/demo/home/Downloads', '~/Downloads', 'dir', '', 'personal', 12 * gb, false, [])
    ];
    const appsChildren: DemoRecord[] = [
      node('/Applications/DevEco-Studio.app', 'DevEco Studio', '/Applications/DevEco-Studio.app', '/Applications/DevEco-Studio.app', 'app', '', 'apps', 19 * gb, false, []),
      node('/Applications/Xcode.app', 'Xcode', '/Applications/Xcode.app', '/Applications/Xcode.app', 'app', '', 'apps', 34 * gb, false, [])
    ];
    const rootChildren: DemoRecord[] = [
      node('group:home', 'Personal Files', '/demo/home', '~', 'group', 'home', 'personal', 194 * gb, true, homeChildren),
      node('group:apps', 'Apps', '/Applications', '/Applications', 'group', 'apps', 'apps', 96 * gb, true, appsChildren),
      node('group:appdata', 'App Data', '/demo/home/Library/Application Support', '~/Library/Application Support', 'group', 'appdata', 'appdata', 52 * gb, false, []),
      node('group:system', 'System', '', '', 'group', 'system', 'system', 70 * gb, false, []),
      node('group:free', 'Free Space', '', '', 'free', 'free', 'free', 588 * gb, false, [])
    ];
    let selected = node('root', 'My Mac', '', '', 'root', '', 'other', 1000 * gb, true, rootChildren);
    if (clean === '/demo/home') {
      selected = node('/demo/home', 'Personal Files', '/demo/home', '~', 'dir', 'home', 'personal', 194 * gb, true, homeChildren);
    } else if (clean === '/demo/home/Projects') {
      selected = node('/demo/home/Projects', 'Projects', '/demo/home/Projects', '~/Projects', 'dir', '', 'personal', 58 * gb, true, projectsChildren);
    } else if (clean === '/demo/home/Library/Caches') {
      selected = node('/demo/home/Library/Caches', 'Caches', '/demo/home/Library/Caches', '~/Library/Caches', 'dir', '', 'cache', 24 * gb, true, cacheChildren);
    } else if (clean === '/Applications') {
      selected = node('/Applications', 'Apps', '/Applications', '/Applications', 'dir', 'apps', 'apps', 96 * gb, true, appsChildren);
    }
    const nowSec = Math.floor(Date.now() / 1000);
    return demoRecord(
      ['machine_id', 'at', 'os', 'path', 'state', 'partial', 'cached', 'scanned_at', 'duration_ms', 'home', 'volume', 'node'],
      [DEMO_MACHINE, nowSec, 'darwin', clean, 'ready', false, !rescan, nowSec, rescan ? 180 : 12, home, volume, selected]
    );
  }

  private demoFileStat(requestedPath: string): DemoRecord {
    const clean = safePath(requestedPath) ? requestedPath : '/demo/ReleaseDesk/README.md';
    const isDir = ['/demo/ReleaseDesk', '/demo/ReleaseDesk/src', '/demo/ReleaseDesk/tests', '/demo/Notes'].includes(clean);
    const defaultMode = isDir ? 0o755 : 0o644;
    const mode = this.fileModes.get(clean) ?? defaultMode;
    const size = isDir ? 0 : (clean.endsWith('CHANGELOG.md') ? 1840 : clean.endsWith('release.ts') ? 1420 : 1290);
    const stat = demoRecord(
      ['path', 'kind', 'size', 'mode', 'owner', 'group', 'mtime', 'ctime', 'birthtime', 'symlink', 'mime'],
      [clean, isDir ? 'dir' : 'file', size, mode, 'demo', 'staff',
        '2026-11-27T08:50:00Z', '2026-11-27T08:45:00Z', '2026-11-20T10:00:00Z', false,
        isDir ? '' : clean.endsWith('.ts') ? 'text/typescript' : 'text/markdown']
    );
    if (isDir) {
      stat['items'] = clean === '/demo/ReleaseDesk' ? 5 : 2;
      stat['items_more'] = false;
    }
    return demoRecord(['stats'], [[stat]]);
  }

  private allMetricsRoute(method: string): DemoRecord {
    if (method !== 'GET') throw new HttpFailure(404, 'demo_unsupported');
    return demoRecord(['machines'], [[this.demoMachineMetrics('1h')]]);
  }

  private agentsRoute(parts: string[], method: string, body: DemoRecord = {}): DemoRecord {
    if (parts.length === 1 && method === 'GET') return demoRecord(['sources'], [[]]);
    if (parts.length === 2 && parts[1] === 'triage') {
      if (method === 'GET') return cloneRecord(this.triageSwitchesData);
      if (method === 'PUT') {
        const boolKeys = ['enabled', 'decide', 'auto_continue', 'wake', 'reply_reminder', 'closeout', 'closeout_ask', 'tool_loop', 'transient_retry'];
        for (const key of boolKeys) {
          if (Wire.has(body, key)) {
            if (typeof body[key] !== 'boolean') throw new HttpFailure(400, 'demo_invalid_input');
            this.triageSwitchesData[key] = body[key] === true;
          }
        }
        if (Wire.has(body, 'reply_reminder_minutes')) {
          const mins = Number(body['reply_reminder_minutes']);
          if (!Number.isInteger(mins) || mins < 0) throw new HttpFailure(400, 'demo_invalid_input');
          this.triageSwitchesData['reply_reminder_minutes'] = mins === 0 ? 30 : mins;
        }
        return cloneRecord(this.triageSwitchesData);
      }
    }
    if (parts.length === 2 && parts[1] === 'display-settings') {
      if (method === 'GET') {
        return demoRecord(['show_botmux', 'configured', 'use_herdr_tab_name', 'keep_seen_unread'], [false, false, false, this.keepSeenUnreadEnabled]);
      }
      if (method === 'PUT') {
        if (typeof body['keep_seen_unread'] === 'boolean') {
          this.keepSeenUnreadEnabled = body['keep_seen_unread'] === true;
        }
        return demoRecord(['show_botmux', 'configured', 'use_herdr_tab_name', 'keep_seen_unread'], [false, false, false, this.keepSeenUnreadEnabled]);
      }
    }
    if (parts.length === 2 && parts[1] === 'sessions' && method === 'GET') return demoRecord(['sessions', 'total', 'hasMore'], [[], 0, false]);
    if (parts.length === 2 && parts[1] === 'hidden' && method === 'GET') return demoRecord(['sessions'], [[]]);
    if (parts.length === 4 && parts[1] === 'sessions' && ['hide', 'unhide'].includes(parts[3]) && method === 'POST') return demoRecord(['ok'], [true]);
    throw new HttpFailure(404, 'demo_unsupported');
  }

  private demoUsageTokens(input: number, cacheWrite: number, cacheRead: number, output: number, req: number): DemoRecord {
    return demoRecord(['in', 'cache_write', 'cache_read', 'out', 'req'], [input, cacheWrite, cacheRead, output, req]);
  }

  private demoUsageDaysList(count: number): DemoRecord[] {
    const out: DemoRecord[] = [];
    const anchor = Date.UTC(2026, 10, 27);
    for (let i = count - 1; i >= 0; i--) {
      const d = new Date(anchor - i * 86400000);
      const dateStr = String(d.getUTCFullYear()).padStart(4, '0') + '-' + String(d.getUTCMonth() + 1).padStart(2, '0') + '-' + String(d.getUTCDate()).padStart(2, '0');
      const wave = (i * 7 + 3) % 11;
      const active = i % 9 !== 4;
      const input = active ? 42000 + wave * 18000 : 0;
      const cacheWrite = active ? 28000 + wave * 9000 : 0;
      const cacheRead = active ? 480000 + wave * 190000 : 0;
      const output = active ? 16000 + wave * 6500 : 0;
      const req = active ? 18 + wave * 4 : 0;
      out.push(demoRecord(['date', 'in', 'cache_write', 'cache_read', 'out', 'req'], [dateStr, input, cacheWrite, cacheRead, output, req]));
    }
    return out;
  }

  private demoUsageProjectsList(): DemoRecord[] {
    const p1 = demoRecord(['key', 'kind', 'group', 'name', 'host', 'machines', 'share', 'tokens'], [
      'git:example.test/example/releasedesk', 'repo', 'development', 'example/releasedesk', 'example.test', 1, 0.58,
      this.demoUsageTokens(240000, 120000, 2850000, 96000, 84)
    ]);
    const p2 = demoRecord(['key', 'kind', 'group', 'name', 'host', 'machines', 'share', 'tokens'], [
      'local:notes', 'local', 'development', 'notes', '', 1, 0.24,
      this.demoUsageTokens(96000, 48000, 1180000, 42000, 36)
    ]);
    const p3 = demoRecord(['key', 'kind', 'group', 'name', 'host', 'machines', 'share', 'tokens'], [
      'folder:Docs', 'folder', 'other', 'Docs', '', 1, 0.11,
      this.demoUsageTokens(44000, 21000, 520000, 18000, 17)
    ]);
    const p4 = demoRecord(['key', 'kind', 'group', 'name', 'host', 'machines', 'share', 'tokens'], [
      'assistant', 'assistant', 'other', '', '', 1, 0.07,
      this.demoUsageTokens(28000, 12000, 310000, 14000, 14)
    ]);
    return [p1, p2, p3, p4];
  }

  private usageRoute(parts: string[], query: Record<string, string>, method: string): DemoRecord {
    if (parts.length === 2 && parts[1] === 'windows' && method === 'GET') {
      const now = Date.now();
      const iso = (offsetMs: number): string => new Date(now + offsetMs).toISOString();
      const claude = demoRecord(['id', 'provider', 'name', 'plan', 'sampled_at', 'stale_at', 'stale', 'local', 'machines', 'sources', 'windows'], [
        'demo-claude', 'claude', 'Claude', 'Max', iso(-20000), iso(3600000), false, false, ['My Mac'], ['oauth'], [
          demoRecord(['label', 'used_percent', 'resets_at', 'window_minutes'], ['5h', 34, iso(3.2 * 3600000), 300]),
          demoRecord(['label', 'used_percent', 'resets_at', 'window_minutes'], ['7d', 52, iso(92 * 3600000), 10080])
        ]
      ]);
      const codex = demoRecord(['id', 'provider', 'name', 'plan', 'sampled_at', 'stale_at', 'stale', 'local', 'machines', 'sources', 'windows'], [
        'demo-codex', 'codex', 'Codex', 'Pro', iso(-35000), iso(3600000), false, false, ['My Mac'], ['cli'], [
          demoRecord(['label', 'used_percent', 'resets_at', 'window_minutes'], ['5h', 18, iso(4.1 * 3600000), 300]),
          demoRecord(['label', 'used_percent', 'resets_at', 'window_minutes'], ['7d', 41, iso(116 * 3600000), 10080])
        ]
      ]);
      return demoRecord(['accounts'], [[claude, codex]]);
    }
    if (parts.length === 2 && parts[1] === 'days' && method === 'GET') {
      const count = Math.max(1, Math.min(371, Number(query['days'] || '84') || 84));
      return demoRecord(['usage'], [demoRecord(['zone', 'stored', 'days'], ['UTC', true, this.demoUsageDaysList(count)])]);
    }
    if (parts.length === 2 && parts[1] === 'hours' && method === 'GET') {
      const total = this.demoUsageTokens(408000, 201000, 4860000, 170000, 151);
      const machines = [
        demoRecord(['id', 'name', 'in', 'cache_write', 'cache_read', 'out', 'req'], [DEMO_MACHINE, 'My Mac', 298000, 146000, 3540000, 124000, 109]),
        demoRecord(['id', 'name', 'in', 'cache_write', 'cache_read', 'out', 'req'], ['demo-linux-box', 'Build Linux', 110000, 55000, 1320000, 46000, 42])
      ];
      const agents = [
        demoRecord(['agent', 'in', 'cache_write', 'cache_read', 'out', 'req'], ['claude', 280000, 140000, 3400000, 115000, 102]),
        demoRecord(['agent', 'in', 'cache_write', 'cache_read', 'out', 'req'], ['codex', 128000, 61000, 1460000, 55000, 49])
      ];
      const hours: DemoRecord[] = [];
      const baseMs = Date.UTC(2026, 10, 27, 0, 0, 0);
      for (let h = 0; h < 24; h++) {
        const ts = Math.floor((baseMs + h * 3600000) / 1000);
        const wave = h >= 8 && h <= 22 ? 1 + ((h * 5 + 2) % 7) : (h % 3 === 0 ? 1 : 0);
        const input = wave * 8500;
        const cw = wave * 4200;
        const cr = wave * 95000;
        const output = wave * 3400;
        const req = wave * 4;
        hours.push(demoRecord(['t', 'date', 'hour', 'in', 'cache_write', 'cache_read', 'out', 'req'], ['2026-11-27', '2026-11-27', h, input, cw, cr, output, req]));
        hours[hours.length - 1]['t'] = ts;
      }
      return demoRecord(['usage'], [demoRecord(['zone', 'stored', 'hours', 'machines', 'agents', 'total'], ['UTC', true, hours, machines, agents, total])]);
    }
    if (parts.length === 2 && parts[1] === 'projects' && method === 'GET') {
      const projects7 = this.demoUsageProjectsList();
      const projects3 = projects7.slice(0, 3);
      const projects1 = projects7.slice(0, 2);
      const ranges = [
        demoRecord(['days', 'total', 'projects', 'not_split'], [1, this.demoUsageTokens(184000, 41000, 980000, 62000, 24), projects1, this.demoUsageTokens(0, 0, 0, 0, 0)]),
        demoRecord(['days', 'total', 'projects', 'not_split'], [3, this.demoUsageTokens(290000, 130000, 2800000, 112000, 72), projects3, this.demoUsageTokens(0, 0, 0, 0, 0)]),
        demoRecord(['days', 'total', 'projects', 'not_split'], [7, this.demoUsageTokens(408000, 201000, 4860000, 170000, 151), projects7, this.demoUsageTokens(0, 0, 0, 0, 0)])
      ];
      return demoRecord(['usage'], [demoRecord(['zone', 'stored', 'ranges'], ['UTC', true, ranges])]);
    }
    if (parts.length === 3 && parts[1] === 'projects' && parts[2] === 'detail' && method === 'GET') {
      const key = query['key'] || '';
      const projects = this.demoUsageProjectsList();
      const match = projects.find((p: DemoRecord) => Wire.text(p, 'key') === key) || projects[0];
      const tok = Wire.object(match, 'tokens');
      const primaryTok = this.demoUsageTokens(
        Math.round(Wire.number(tok, 'in', 100000) * 0.72),
        Math.round(Wire.number(tok, 'cache_write', 50000) * 0.72),
        Math.round(Wire.number(tok, 'cache_read', 1000000) * 0.72),
        Math.round(Wire.number(tok, 'out', 40000) * 0.72),
        Math.max(1, Math.round(Wire.number(tok, 'req', 30) * 0.72))
      );
      const secondaryTok = this.demoUsageTokens(
        Math.max(0, Wire.number(tok, 'in', 100000) - Wire.number(primaryTok, 'in', 0)),
        Math.max(0, Wire.number(tok, 'cache_write', 50000) - Wire.number(primaryTok, 'cache_write', 0)),
        Math.max(0, Wire.number(tok, 'cache_read', 1000000) - Wire.number(primaryTok, 'cache_read', 0)),
        Math.max(0, Wire.number(tok, 'out', 40000) - Wire.number(primaryTok, 'out', 0)),
        Math.max(1, Wire.number(tok, 'req', 30) - Wire.number(primaryTok, 'req', 0))
      );
      const projectHours: DemoRecord[] = [];
      const baseMs = Date.UTC(2026, 10, 27, 0, 0, 0);
      for (let h = 0; h < 24; h++) {
        const ts = Math.floor((baseMs + h * 3600000) / 1000);
        const weight = h >= 9 && h <= 21 ? ((h * 3 + 1) % 5) + 1 : 0;
        projectHours.push(demoRecord(['t', 'hour', 'tokens'], [
          ts, h, this.demoUsageTokens(weight * 4200, weight * 2100, weight * 52000, weight * 1800, weight * 2)
        ]));
      }
      const breakdown = (days: number): DemoRecord => demoRecord(
        ['days', 'total', 'share', 'cache_hit', 'machines', 'agents', 'models', 'launchers', 'places'],
        [
          days,
          cloneRecord(tok),
          Wire.number(match, 'share', 0.5),
          0.88,
          [
            demoRecord(['key', 'name', 'tokens'], [DEMO_MACHINE, 'My Mac', cloneRecord(primaryTok)]),
            demoRecord(['key', 'name', 'tokens'], ['demo-linux-box', 'Build Linux', cloneRecord(secondaryTok)])
          ],
          [
            demoRecord(['key', 'name', 'tokens'], ['claude', 'Claude', cloneRecord(primaryTok)]),
            demoRecord(['key', 'name', 'tokens'], ['codex', 'Codex', cloneRecord(secondaryTok)])
          ],
          [
            demoRecord(['key', 'name', 'tokens'], ['claude-sonnet-4-6', 'Claude Sonnet 4.6', cloneRecord(primaryTok)]),
            demoRecord(['key', 'name', 'tokens'], ['gpt-5.3-codex', 'GPT-5.3 Codex', cloneRecord(secondaryTok)])
          ],
          [
            demoRecord(['key', 'name', 'tokens'], ['claude', 'Claude Code', cloneRecord(primaryTok)]),
            demoRecord(['key', 'name', 'tokens'], ['', '', cloneRecord(secondaryTok)])
          ],
          [
            demoRecord(['machine', 'machine_name', 'place', 'worktree', 'tokens'], [DEMO_MACHINE, 'My Mac', '/demo/ReleaseDesk', false, cloneRecord(primaryTok)]),
            demoRecord(['machine', 'machine_name', 'place', 'worktree', 'tokens'], ['demo-linux-box', 'Build Linux', '/demo/ReleaseDesk/.worktrees/perf', true, cloneRecord(secondaryTok)])
          ]
        ]
      );
      return demoRecord(['usage'], [demoRecord(['zone', 'stored', 'project', 'ranges', 'days', 'hours'], [
        'UTC', true, cloneRecord(match), [breakdown(1), breakdown(3), breakdown(7)], this.demoUsageDaysList(7), projectHours
      ])]);
    }
    throw new HttpFailure(404, 'demo_unsupported');
  }

  private demoMachineMetrics(range: string): DemoRecord {
    const now = Math.floor(Date.now() / 1000);
    const span = range === '24h' ? 86400 : range === '6h' ? 21600 : 3600;
    const step = Math.floor(span / 24);
    const points: DemoRecord[] = [];
    for (let i = 0; i <= 24; i++) {
      const t = now - (24 - i) * step;
      const cpu = Math.round((20 + 11 * Math.sin(i * 0.45) + 4 * Math.cos(i * 0.9)) * 10) / 10;
      const mem = Math.round((18.2 + 0.8 * Math.sin(i * 0.3)) * 1024 * 1024 * 1024);
      const load = Math.round((1.8 + 0.7 * Math.sin(i * 0.4)) * 100) / 100;
      const rx = Math.round(310000 + 180000 * Math.abs(Math.sin(i * 0.55)));
      const tx = Math.round(92000 + 55000 * Math.abs(Math.cos(i * 0.55)));
      points.push(demoRecord(['t', 'cpu', 'mem', 'load', 'rx', 'tx'], [t, cpu, mem, load, rx, tx]));
    }
    const system = demoRecord(['os', 'distro', 'name', 'version', 'cores', 'memory'],
      ['darwin', 'macos', 'macOS Sequoia', '15.6', 12, 38654705664]);
    const latest = demoRecord(['cpu', 'load', 'mem_used', 'mem_total', 'disk_used', 'disk_total', 'net_rx', 'net_tx'],
      [28.4, 2.4, 19327352832, 38654705664, 412316860416, 1000204886016, 485000, 142000]);
    const today = demoRecord(['in', 'out', 'cache_write', 'cache_read'], [184000, 62000, 41000, 980000]);
    const usage = demoRecord(['per_minute', 'today', 'recent'], [12400, today, [8200, 9600, 11200, 10800, 13400, 12900, 11800, 12400]]);
    return demoRecord(['machine_id', 'system', 'latest', 'points', 'usage'], [DEMO_MACHINE, system, latest, points, usage]);
  }

  private demoDirectory(requestedPath: string): DemoRecord {
    const clean = safePath(requestedPath) ? requestedPath : '/demo/ReleaseDesk';
    const entry = (name: string, dir: boolean, size: number): DemoRecord =>
      demoRecord(['name', 'dir', 'symlink', 'link_target', 'link_broken', 'size', 'mtime', 'ignored'],
        [name, dir, false, '', false, size, '2026-11-27T08:50:00Z', false]);
    const rows: DemoRecord[] = clean === '/demo/Notes'
      ? [entry('architecture.md', false, 2480), entry('release-checklist.md', false, 1640)]
      : clean.endsWith('/src')
        ? [entry('release.ts', false, 1420), entry('index.ts', false, 680)]
        : clean.endsWith('/tests')
          ? [entry('release.test.ts', false, 1920)]
          : [
              entry('src', true, 0),
              entry('tests', true, 0),
              entry('CHANGELOG.md', false, 1840),
              entry('README.md', false, 1290),
              entry('package.json', false, 540),
              entry('metrics.csv', false, utf8Bytes(DEMO_METRICS_CSV)),
              entry('benchmarks.tsv', false, utf8Bytes(DEMO_BENCHMARKS_TSV)),
              entry('release-analysis.ipynb', false, utf8Bytes(DEMO_NOTEBOOK_IPYNB)),
              entry('release-report.html', false, utf8Bytes(DEMO_REPORT_HTML)),
              entry('report.css', false, utf8Bytes(DEMO_REPORT_CSS)),
              entry('diagram.svg', false, utf8Bytes(DEMO_DIAGRAM_SVG)),
              entry('release-chime.wav', false, Math.floor((DEMO_WAV_BASE64.length * 3) / 4)),
              entry('preview-card.png', false, Math.floor((DEMO_PNG_BASE64.length * 3) / 4))
            ];
    return demoRecord(['path', 'truncated', 'entries'], [clean, false, rows]);
  }

  private demoFileRead(path: string): DemoRecord {
    const name = path.split('/').pop() || 'README.md';
    if (name === 'release-chime.wav') {
      return demoRecord(
        ['name', 'size', 'mime', 'data', 'offset', 'next', 'truncated'],
        [name, Math.floor((DEMO_WAV_BASE64.length * 3) / 4), 'audio/wav', DEMO_WAV_BASE64, 0, 0, false]
      );
    }
    if (name === 'preview-card.png') {
      return demoRecord(
        ['name', 'size', 'mime', 'data', 'offset', 'next', 'truncated'],
        [name, Math.floor((DEMO_PNG_BASE64.length * 3) / 4), 'image/png', DEMO_PNG_BASE64, 0, 0, false]
      );
    }
    const bodies: Record<string, string> = {
      'CHANGELOG.md': '# v2.4.0\n\n## Highlights\n- Foldable 3-column Live Workbench for tri-fold & tablet layouts\n- iOS 26 borderless Liquid Glass card hierarchy\n\n## Fixes\n- Per-core machine load formatting (`Load 2.4 · 0.2/core`)\n',
      'release.ts': 'export interface CheckResult {\n  name: string;\n  passed: boolean;\n  skipped?: boolean;\n}\n\nexport function verifyReleaseGate(checks: CheckResult[]): boolean {\n  return checks.every((item) => item.passed && !item.skipped);\n}\n',
      'README.md': '# ReleaseDesk\n\nSynthetic sample workspace for offline Persona preview.\n\n1. Inspect files & diffs safely on-device.\n2. Review release checklist tasks and approval gates.\n',
      'metrics.csv': DEMO_METRICS_CSV,
      'benchmarks.tsv': DEMO_BENCHMARKS_TSV,
      'release-analysis.ipynb': DEMO_NOTEBOOK_IPYNB,
      'release-report.html': DEMO_REPORT_HTML,
      'report.css': DEMO_REPORT_CSS,
      'diagram.svg': DEMO_DIAGRAM_SVG
    };
    const mimes: Record<string, string> = {
      'metrics.csv': 'text/csv; charset=utf-8',
      'benchmarks.tsv': 'text/tab-separated-values; charset=utf-8',
      'release-analysis.ipynb': 'application/x-ipynb+json; charset=utf-8',
      'release-report.html': 'text/html; charset=utf-8',
      'report.css': 'text/css; charset=utf-8',
      'diagram.svg': 'image/svg+xml; charset=utf-8'
    };
    const text = bodies[name] || ('// Sample preview file: ' + (safePath(path) ? path : '/demo/ReleaseDesk/' + name) + '\n');
    const mime = mimes[name] || 'text/plain; charset=utf-8';
    return demoRecord(['name', 'size', 'mime', 'text', 'offset', 'next', 'truncated'],
      [name, utf8Bytes(text), mime, text, 0, 0, false]);
  }

  private demoGitStatus(): DemoRecord {
    const file = (path: string, index: string, worktree: string, added: number, deleted: number): DemoRecord =>
      demoRecord(['path', 'orig_path', 'index', 'worktree', 'added', 'deleted', 'binary'], [path, '', index, worktree, added, deleted, false]);
    const commit = (hash: string, subject: string, date: string): DemoRecord =>
      demoRecord(['hash', 'subject', 'author', 'date'], [hash, subject, 'Demo Builder', date]);
    return demoRecord(['is_repo', 'root', 'branch', 'upstream', 'ahead', 'behind', 'gone', 'stashes', 'head', 'commits', 'files'], [
      true, '/demo/ReleaseDesk', 'main', 'origin/main', 1, 0, false, 0,
      commit('a1b2c3d', 'polish(ui): refine Liquid Glass spacing and per-core load', '2026-11-27T08:45:00Z'),
      [
        commit('a1b2c3d', 'polish(ui): refine Liquid Glass spacing and per-core load', '2026-11-27T08:45:00Z'),
        commit('9e8d7c6', 'feat(workbench): add Next Unread relay navigation', '2026-11-27T07:20:00Z')
      ],
      [
        file('src/release.ts', 'M', '.', 12, 3),
        file('CHANGELOG.md', '.', 'M', 8, 1)
      ]
    ]);
  }

  private demoGitDiff(path: string): DemoRecord {
    const target = path || 'src/release.ts';
    const diff = target === 'CHANGELOG.md'
      ? 'diff --git a/CHANGELOG.md b/CHANGELOG.md\n--- a/CHANGELOG.md\n+++ b/CHANGELOG.md\n@@ -1,4 +1,6 @@\n # Changelog\n \n+## v2.4.0\n+- Foldable 3-column Live Workbench & Next Unread relay\n+- iOS 26 borderless Liquid Glass refinement\n'
      : 'diff --git a/src/release.ts b/src/release.ts\n--- a/src/release.ts\n+++ b/src/release.ts\n@@ -1,6 +1,8 @@\n export interface CheckResult {\n   name: string;\n   passed: boolean;\n+  skipped?: boolean;\n }\n \n export function verifyReleaseGate(checks: CheckResult[]): boolean {\n-  return checks.every((item) => item.passed);\n+  return checks.every((item) => item.passed && !item.skipped);\n }\n';
    return demoRecord(['diff', 'truncated'], [diff, false]);
  }

  private sessionsRoute(parts: string[], method: string, body: DemoRecord, operationId: string): DemoRecord {
    if (parts.length === 1 && method === 'GET') return demoRecord(['sessions'], [cloneRecords(this.activeSessions())]);
    if (parts.length === 2 && parts[1] === 'archived' && method === 'GET')
      return demoRecord(['sessions'], [cloneRecords(this.sessionsData.filter((item: DemoRecord) => Wire.bool(item, 'archived')))]);
    if (parts.length === 1 && method === 'POST') return this.createAgentRecord(body);
    if (parts.length < 3 || parts[1] !== DEMO_MACHINE) throw new HttpFailure(404, 'demo_session_not_found');
    const sessionId = parts[2], action = parts[3] || '';
    const session = this.sessionsData.find((item: DemoRecord) => Wire.text(item, 'machine_id') === parts[1] && Wire.text(item, 'session_id') === sessionId);
    const record = session || this.conversationsData.find((item: DemoRecord) =>
      Wire.text(item, 'machine_id') === parts[1] && (Wire.text(item, 'session_id') || Wire.text(item, 'id')) === sessionId);
    if (!record) throw new HttpFailure(404, 'demo_session_not_found');
    if (!action && method === 'GET') return demoRecord(['session'], [cloneRecord(record)]);
    if (parts.length === 6 && parts[3] === 'items' && parts[5] === 'full' && method === 'GET') {
      const items = this.transcripts.get(this.transcriptKey(DEMO_MACHINE, sessionId)) || [];
      const found = items.find((item: DemoRecord) => Wire.text(item, 'id') === parts[4]);
      if (!found) throw new HttpFailure(404, 'item_not_found');
      return cloneRecord(found);
    }
    if (action === 'info' && parts.length === 4 && method === 'GET') {
      return this.demoSessionInfo(record, sessionId);
    }
    if (action === 'items' && method === 'GET') return this.transcript(record, sessionId);
    if (action === 'messages' && method === 'POST') {
      if (Wire.has(body, 'images') || Wire.has(body, 'files')) throw new HttpFailure(501, 'demo_unsupported');
      const text = nonEmpty(Wire.text(body, 'text'), MAX_TEXT_BYTES), clientId = nonEmpty(Wire.text(body, 'client_msg_id', operationId), 200);
      const editGroupId = Wire.text(body, 'edit_group_id');
      this.appendChat(DEMO_MACHINE, sessionId, text, clientId, editGroupId); return demoRecord(['accepted', 'state'], [true, 'done']);
    }
    if (action === 'rewind' && parts.length === 4 && method === 'POST') {
      return this.demoRewind(record, sessionId, body);
    }
    if (action === 'rename' && method === 'POST') {
      const title = Wire.text(body, 'title'), tab = Wire.text(body, 'tab_name');
      if (!title.trim() && !tab.trim()) throw new HttpFailure(400, 'demo_invalid_input');
      const next = cloneRecord(record);
      if (title.trim()) {
        next['title'] = nonEmpty(title);
        next['title_source'] = 'manual';
        next['title_manual'] = true;
      }
      if (tab.trim()) next['slot_name'] = nonEmpty(tab);
      this.replaceChatRecord(record, next);
      return demoRecord(['session'], [cloneRecord(next)]);
    }
    if (action === 'autoname' && method === 'POST') {
      if (!session || Wire.bool(record, 'assistant')) throw new HttpFailure(400, 'assistant_session');
      const prevTitle = Wire.text(record, 'title');
      const autoMap: Record<string, string> = {
        'Review release checks': 'Release audit & plan sign-off',
        'Prepare the changelog': 'v2.4 changelog & diff check',
        'Organize project notes': 'Notes architecture milestone summary'
      };
      const generated = autoMap[prevTitle] || (prevTitle.startsWith('Summary: ') ? prevTitle : 'Summary: ' + (prevTitle || 'Agent session'));
      const next = cloneRecord(record);
      next['title'] = generated;
      next['title_source'] = 'auto';
      next['title_manual'] = false;
      this.replaceChatRecord(record, next);
      return demoRecord(['ok', 'title', 'title_source', 'changed'], [true, generated, 'auto', generated !== prevTitle]);
    }
    if ((action === 'unarchive' || action === 'archive') && method === 'POST') {
      if (!session || Wire.bool(record, 'assistant')) throw new HttpFailure(400, 'demo_unsupported');
      const archived = action === 'archive';
      record['archived'] = archived;
      record['updated_at'] = '2026-11-27T09:15:00Z';
      return demoRecord(['ok'], [true]);
    }
    if (action === 'seen' && method === 'POST') {
      record['state'] = 'idle'; record['unread'] = false;
      return demoRecord(['session'], [cloneRecord(record)]);
    }
    if (action === 'close' && method === 'POST') {
      if (!session) throw new HttpFailure(404, 'demo_unsupported');
      record['status'] = 'done'; record['state'] = 'done'; record['closed_at'] = '2026-11-11T09:30:00Z';
      return demoRecord(['session'], [cloneRecord(record)]);
    }
    if (!action && method === 'DELETE') {
      if (!session) throw new HttpFailure(404, 'demo_unsupported');
      this.sessionsData = this.sessionsData.filter((item: DemoRecord) => item !== record);
      this.interactionsData = this.interactionsData.filter((item: DemoRecord) => Wire.text(item, 'session_id') !== sessionId);
      this.transcripts.delete(this.transcriptKey(DEMO_MACHINE, sessionId));
      return demoRecord(['deleted'], [true]);
    }
    if (parts.length === 5 && parts[3] === 'queue' && parts[4] === 'send-now' && method === 'POST') {
      const dequeued = this.dequeueSessionQueue(record, DEMO_MACHINE, sessionId, true);
      if (dequeued === 0) throw new HttpFailure(409, 'nothing_queued');
      return demoRecord(['session', 'state'], [cloneRecord(record), 'done']);
    }
    if (action === 'queue' && parts.length === 4 && method === 'POST') {
      const rawKeep = body['keep'];
      if (!Array.isArray(rawKeep)) throw new HttpFailure(400, 'demo_invalid_input');
      const rawQueued = Array.isArray(record['queued']) ? (record['queued'] as Object[]) : [];
      const relayedCount = Math.min(Math.max(Math.floor(Wire.number(record, 'queued_relayed', 0)), 0), rawQueued.length);
      const ownCount = rawQueued.length - relayedCount;
      if (ownCount === 0) throw new HttpFailure(409, 'nothing_queued');
      const ownEntries = rawQueued.slice(0, ownCount);
      const relayedEntries = rawQueued.slice(ownCount);
      const keepIndices: number[] = [];
      const seen = new Set<number>();
      for (const candidate of rawKeep as Object[]) {
        if (typeof candidate !== 'number' || !Number.isInteger(candidate) || candidate < 0 || candidate >= ownCount || seen.has(candidate)) {
          throw new HttpFailure(400, 'demo_invalid_input');
        }
        seen.add(candidate);
        keepIndices.push(candidate);
      }
      const nextOwn = keepIndices.map((idx: number): Object => ownEntries[idx]);
      record['queued'] = nextOwn.concat(relayedEntries);
      record['queued_relayed'] = relayedEntries.length;
      const previousStrings = ownEntries.map((entry: Object): string => {
        if (typeof entry === 'string') return entry;
        if (entry && typeof entry === 'object') return Wire.text(entry as DemoRecord, 'text', Wire.text(entry as DemoRecord, 'body'));
        return '';
      });
      return demoRecord(['queue'], [previousStrings]);
    }
    if (action === 'fork' && parts.length === 4 && method === 'POST') {
      if (Wire.bool(record, 'main')) throw new HttpFailure(400, 'fork_unsupported');
      const atItemId = Wire.text(body, 'at_item_id').trim();
      const sourceItems = cloneRecords(this.transcripts.get(this.transcriptKey(DEMO_MACHINE, sessionId)) || []);
      let copiedItems = sourceItems;
      if (atItemId) {
        const idx = sourceItems.findIndex((item: DemoRecord) => Wire.text(item, 'id') === atItemId);
        if (idx < 0) throw new HttpFailure(409, 'fork_item_missing');
        copiedItems = sourceItems.slice(0, idx + 1);
      }
      const newId = 'demo-fork-' + (++this.counter);
      const sourceTitle = Wire.text(record, 'title', 'Chat');
      const forkedTitle = 'Branch: ' + sourceTitle;
      if (session) {
        this.ensureRoom(this.sessionsData);
        const forked = cloneRecord(record);
        forked['id'] = newId;
        forked['session_id'] = newId;
        forked['title'] = forkedTitle;
        forked['status'] = 'idle';
        forked['state'] = 'idle';
        forked['queued'] = [];
        forked['queued_relayed'] = 0;
        forked['can_fork'] = true;
        forked['updated_at'] = '2026-11-27T09:10:00Z';
        this.sessionsData.unshift(forked);
      } else {
        this.ensureRoom(this.conversationsData);
        const forked = cloneRecord(record);
        forked['id'] = newId;
        forked['session_id'] = newId;
        forked['title'] = forkedTitle;
        forked['main'] = false;
        forked['kind'] = 'recent';
        forked['archived'] = false;
        forked['can_fork'] = true;
        forked['updated_at'] = '2026-11-27T09:10:00Z';
        this.conversationsData.push(forked);
      }
      this.transcripts.set(this.transcriptKey(DEMO_MACHINE, newId), copiedItems);
      return demoRecord(['session_id'], [newId]);
    }
    if (action === 'modes' && method === 'POST') {
      const keys = Object.keys(body);
      if (keys.length === 0) throw new HttpFailure(400, 'demo_invalid_input');
      if (Wire.has(body, 'service_tier')) {
        if (keys.length !== 1) throw new HttpFailure(400, 'demo_invalid_input');
        const tier = Wire.text(body, 'service_tier');
        const tiers = Wire.rows(record, 'service_tiers').map((t: DemoRecord) => Wire.text(t, 'id'));
        if (!tier || !tiers.includes(tier)) throw new HttpFailure(409, 'speed_unsupported');
        record['service_tier'] = tier;
        return demoRecord(['ok', 'service_tier'], [true, tier]);
      }
      if (Wire.has(body, 'effort')) record['effort'] = Wire.text(body, 'effort');
      if (Wire.has(body, 'permission_mode')) record['permission_mode'] = Wire.text(body, 'permission_mode');
      if (Wire.has(body, 'model')) record['model'] = Wire.text(body, 'model');
      return demoRecord(['ok'], [true]);
    }
    if (action === 'interrupt' && method === 'POST') {
      record['status'] = 'interrupted';
      record['state'] = 'idle';
      record['last_text'] = 'Interrupted in local demo.';
      return demoRecord(['state'], ['done']);
    }
    if (action === 'screen' && method === 'GET') {
      const text = [
        '$ npm test -- release-gate',
        '  ✓ verifyReleaseGate enforces zero skipped checks (1.4ms)',
        '  ✓ privacy check clean across changed files (0.9ms)',
        '  ✓ bundle assets & localization keys verified (1.1ms)',
        '',
        'Summary: 42 passed, 0 failed (local demo preview)'
      ].join('\n');
      return demoRecord(['text'], [text]);
    }
    throw new HttpFailure(404, 'demo_unsupported');
  }

  private demoSessionInfo(record: DemoRecord, session: string): DemoRecord {
    const key = this.transcriptKey(DEMO_MACHINE, session);
    const items = this.transcripts.get(key) || [];
    const turns = items.filter((it: DemoRecord) => Wire.text(it, 'role') === 'user' && Wire.text(it, 'kind') === 'text').length;
    const info = demoRecord(
      ['session_id', 'machine_id', 'model', 'launcher', 'version', 'permission_mode', 'effort', 'cwd', 'git_branch', 'started_at', 'turns', 'output_tokens'],
      [
        session,
        DEMO_MACHINE,
        Wire.text(record, 'model'),
        Wire.text(record, 'launcher'),
        '2.1.0-demo',
        Wire.text(record, 'permission_mode', 'default'),
        Wire.text(record, 'effort', 'medium'),
        Wire.text(record, 'cwd', '/demo/ReleaseDesk'),
        Wire.text(record, 'git_branch', Wire.text(record, 'branch', 'main')),
        '2026-11-27T08:00:00Z',
        turns,
        2400
      ]
    );
    if (Wire.has(record, 'context_tokens')) info['context_tokens'] = record['context_tokens'];
    if (Wire.has(record, 'context_window')) info['context_window'] = record['context_window'];
    if (Wire.has(record, 'prompt_cache')) info['prompt_cache'] = cloneRecord(Wire.object(record, 'prompt_cache'));
    return info;
  }

  private demoRewind(record: DemoRecord, session: string, body: DemoRecord): DemoRecord {
    const caps = Wire.object(record, 'capabilities');
    if (Wire.has(record, 'capabilities') && Wire.bool(caps, 'rewind') === false) {
      throw new HttpFailure(400, 'rewind_unsupported');
    }
    const restore = Wire.text(body, 'restore', 'conversation');
    if (restore !== 'conversation' && restore !== 'code_and_conversation') {
      throw new HttpFailure(400, 'demo_invalid_input');
    }
    if (restore === 'code_and_conversation' && Wire.bool(caps, 'rewind_code') !== true) {
      throw new HttpFailure(400, 'rewind_unsupported');
    }
    const key = this.transcriptKey(DEMO_MACHINE, session);
    const currentHistory = this.transcriptHistory.get(key) || ('demo-hist-' + session);
    const expectedHistory = Wire.text(body, 'expected_history');
    if (expectedHistory && expectedHistory !== currentHistory) {
      throw new HttpFailure(409, 'rewind_mismatch');
    }
    const items = this.transcripts.get(key) || [];
    const targetItemId = Wire.text(body, 'target_item_id');
    const promptText = Wire.text(body, 'prompt');
    const targetIdx = targetItemId
      ? items.findIndex((it: DemoRecord) => Wire.text(it, 'id') === targetItemId)
      : items.findIndex((it: DemoRecord) => Wire.text(it, 'role') === 'user' && Wire.text(it, 'text') === promptText);
    if (targetIdx < 0) throw new HttpFailure(409, 'rewind_nothing');
    const targetItem = items[targetIdx];
    const reason = Wire.text(body, 'reason', 'rewind');
    const existingGroup = Wire.object(targetItem, 'branch_group');
    const existingGroupId = Wire.text(existingGroup, 'group_id');
    const groupId = existingGroupId || ('demo-bg-' + (++this.counter));
    const anchorItemId = targetIdx > 0 ? Wire.text(items[targetIdx - 1], 'id') : '';
    const branchId = 'demo-br-' + (++this.counter);
    const rewoundSlice = cloneRecords(items.slice(targetIdx));
    const existingVersions = cloneRecords(this.demoGroupVersions.get(groupId) || []).filter(
      (v: DemoRecord) => !Wire.bool(v, 'current'),
    );
    const versionIndex = existingVersions.length + 1;
    const preview = (Wire.text(targetItem, 'text') || promptText).slice(0, 120);
    const archivedVersion = demoRecord(
      ['branch_id', 'version_index', 'kind', 'preview', 'item_count', 'created_at'],
      [branchId, versionIndex, reason === 'edit' ? 'edit' : 'rewind', preview, rewoundSlice.length, new Date().toISOString()]
    );
    this.demoGroupVersions.set(groupId, existingVersions.concat([archivedVersion]));
    this.demoBranches.set(branchId, demoRecord(
      ['branch_id', 'group_id', 'anchor_item_id', 'replaced_item_id', 'version_index', 'kind', 'read_only', 'partial', 'item_count', 'created_at', 'items', 'feed'],
      [branchId, groupId, anchorItemId, Wire.text(targetItem, 'id'), versionIndex, reason === 'edit' ? 'edit' : 'rewind', true, false, rewoundSlice.length, new Date().toISOString(), rewoundSlice, []]
    ));
    this.transcripts.set(key, items.slice(0, targetIdx));
    const nextHistory = 'demo-hist-' + session + '-' + (++this.counter);
    this.transcriptHistory.set(key, nextHistory);
    if (reason === 'edit') {
      this.pendingEditGroups.set(key, demoRecord(['group_id', 'anchor_item_id', 'branch_id'], [groupId, anchorItemId, branchId]));
    } else {
      const tails = cloneRecords(this.demoTailBranches.get(key) || []);
      tails.push(demoRecord(
        ['branch_id', 'group_id', 'anchor_item_id', 'kind', 'preview', 'item_count', 'created_at'],
        [branchId, groupId, anchorItemId, 'rewind', preview, rewoundSlice.length, new Date().toISOString()]
      ));
      this.demoTailBranches.set(key, tails);
    }
    const effectivePrompt = promptText || Wire.text(targetItem, 'text');
    return demoRecord(
      ['prompt', 'restore', 'input_cleared', 'code_restored', 'branch_id', 'branch_group_id', 'history'],
      [effectivePrompt, restore, reason !== 'edit', restore === 'code_and_conversation', branchId, groupId, nextHistory]
    );
  }

  private transcript(record: DemoRecord, session: string): DemoRecord {
    const items = cloneRecords(this.transcripts.get(this.transcriptKey(Wire.text(record, 'machine_id'), session)) || []);
    const last = items.length ? Wire.number(items[items.length - 1], 'seq') : 0;
    return demoRecord(['items', 'from_seq', 'to_seq', 'has_more', 'more_after', 'backlog'],
      [items, items.length ? Wire.number(items[0], 'seq') : 0, last, false, false, false]);
  }

  private createAgentRecord(body: DemoRecord): DemoRecord {
    const machine = Wire.text(body, 'machine_id'), requestedCwd = Wire.text(body, 'cwd'), cwd = requestedCwd || '/demo/ReleaseDesk';
    const launcher = Wire.text(body, 'launcher');
    const first = Wire.text(body, 'prompt');
    const prompt = first || !launcher ? nonEmpty(first, MAX_TEXT_BYTES) : '';
    if (machine !== DEMO_MACHINE || !safePath(cwd) || !['', 'codex', 'claude', 'gemini'].includes(launcher)) throw new HttpFailure(400, 'demo_invalid_input');
    this.ensureRoom(this.sessionsData);
    const todoId = Wire.text(body, 'todo_id');
    const todo = todoId ? this.todosData.find((item: DemoRecord) => Wire.text(item, 'id') === todoId) : undefined;
    if (todoId && !todo) throw new HttpFailure(404, 'demo_todo_not_found');
    const id = 'demo-agent-' + (++this.counter), title = prompt.split(/\r?\n/)[0].trim().slice(0, 80) || 'New agent';
    const capabilities = demoRecord(
      ['read', 'send', 'approve', 'interrupt', 'terminal', 'close', 'rename', 'rewind', 'edit_in_place', 'rewind_code'],
      [true, true, true, true, true, true, true, true, true, true]
    );
    const session = demoRecord(['id', 'session_id', 'machine_id', 'manager', 'title', 'state', 'status', 'cwd', 'repo_root', 'worktree',
      'branch', 'source_kind', 'assistant', 'archived', 'can_fork', 'capabilities', 'created_at', 'updated_at'],
      [id, id, DEMO_MACHINE, DEMO_MANAGER, title, 'working', 'working', cwd, cwd, cwd, 'demo', 'live', false, false, true,
        capabilities, '2026-11-11T09:30:00Z', '2026-11-11T09:30:00Z']);
    if (launcher) { session['launcher'] = launcher; session['agent'] = launcher; }
    if (Wire.text(body, 'model')) session['model'] = Wire.text(body, 'model');
    if (!prompt) { session['state'] = 'idle'; session['status'] = 'idle'; }
    const tab = Wire.text(body, 'tab_name').trim();
    if (tab) session['slot_name'] = nonEmpty(tab);
    this.sessionsData.unshift(session);
    if (todo) {
      const agents = Wire.rows(todo, 'agents').filter((item: DemoRecord) => Wire.text(item, 'session_id') !== id);
      agents.push(demoRecord(['machine_id', 'session_id', 'title', 'cwd', 'agent', 'source', 'linked_at'],
        [DEMO_MACHINE, id, title, cwd, launcher, 'manual', '2026-11-11T09:30:00Z']));
      todo['agents'] = agents;
    }
    this.transcripts.set(this.transcriptKey(DEMO_MACHINE, id), prompt ? [this.item('user', prompt), this.item('assistant', 'A sample agent was created inside the local demo.')] : []);
    return demoRecord(['session'], [cloneRecord(session)]);
  }

  private interactions(parts: string[], method: string, body: DemoRecord): DemoRecord {
    if (parts.length === 1 && method === 'GET') return demoRecord(['interactions'],
      [cloneRecords(this.interactionsData.filter((item: DemoRecord) => Wire.text(item, 'status') === 'open'))]);
    if (parts.length === 3 && parts[2] === 'resolve' && method === 'POST') {
      const request = this.interactionsData.find((item: DemoRecord) => Wire.text(item, 'id') === parts[1]);
      if (!request || Wire.text(request, 'status') !== 'open') throw new HttpFailure(409, 'request_updated');
      const interaction = Wire.object(request, 'interaction');
      if (Wire.text(interaction, 'kind') !== 'plan' || typeof body['approve'] !== 'boolean' || Object.keys(body).some((key: string) => !['approve', 'feedback'].includes(key)))
        throw new HttpFailure(400, 'demo_invalid_resolution');
      request['status'] = 'resolved'; request['resolution'] = cloneRecord(body);
      interaction['status'] = 'resolved'; request['interaction'] = interaction;
      const session = this.sessionsData.find((item: DemoRecord) => Wire.text(item, 'session_id') === Wire.text(request, 'session_id'));
      if (session) { session['status'] = body['approve'] ? 'working' : 'interrupted'; session['state'] = body['approve'] ? 'working' : 'idle'; }
      if (session) this.appendTranscript(DEMO_MACHINE, Wire.text(session, 'session_id'), [this.item('assistant', body['approve'] ? 'Plan approved in the local demo.' : 'Plan declined in the local demo.')]);
      return demoRecord(['status'], ['resolved']);
    }
    throw new HttpFailure(404, 'demo_unsupported');
  }

  private preferences(kind: string, parts: string[], method: string, body: DemoRecord): DemoRecord {
    if (parts.length !== 1) throw new HttpFailure(404, 'demo_unsupported');
    const current = kind === 'pins' ? this.pinsData : this.mutesData;
    if (method === 'GET') return cloneRecord(current);
    if (method !== 'PUT') throw new HttpFailure(404, 'demo_unsupported');
    const spaces = this.safeStringList(body, 'spaces'), sessions = this.safeStringList(body, 'sessions');
    const next = demoRecord(['spaces', 'sessions'], [spaces, sessions]);
    if (kind === 'mutes') next['allowed'] = this.safeStringList(body, 'allowed');
    if (Object.keys(body).some((key: string) => !['spaces', 'sessions', 'allowed'].includes(key)) || kind === 'pins' && Wire.has(body, 'allowed'))
      throw new HttpFailure(400, 'demo_invalid_input');
    if (kind === 'pins') this.pinsData = next; else this.mutesData = next;
    return cloneRecord(next);
  }

  private safeStringList(body: DemoRecord, key: string): string[] {
    const value = body[key];
    if (!Array.isArray(value) || (value as Object[]).length > 512 || (value as Object[]).some((item: Object) => typeof item !== 'string' || utf8Bytes(item as string) > 512))
      throw new HttpFailure(400, 'demo_invalid_input');
    return (value as Object[]).map((item: Object) => item as string).filter((item: string, index: number, all: string[]) => all.indexOf(item) === index);
  }

  private todosRoute(parts: string[], query: Record<string, string>, method: string, body: DemoRecord): DemoRecord {
    if (parts.length === 1 && method === 'GET') return demoRecord(['todos'], [cloneRecords(this.todosData)]);
    if (parts.length === 1 && method === 'POST') {
      this.ensureRoom(this.todosData);
      const title = nonEmpty(Wire.text(body, 'title')), notes = textWithin(Wire.text(body, 'notes'), 20000);
      const todo = demoRecord(['id', 'manager', 'title', 'notes', 'state', 'status', 'origin', 'created_at', 'updated_at', 'agents', 'spaces'],
        ['demo-todo-' + (++this.counter), DEMO_MANAGER, title, notes, 'not_started', 'not_started', 'manual',
          '2026-11-11T09:30:00Z', '2026-11-11T09:30:00Z', [], []]);
      this.todosData.unshift(todo); return demoRecord(['todo'], [cloneRecord(todo)]);
    }
    if (parts.length < 2) throw new HttpFailure(404, 'demo_todo_not_found');
    const id = parts[1], todo = this.todosData.find((item: DemoRecord) => Wire.text(item, 'id') === id);
    if (!todo) throw new HttpFailure(404, 'demo_todo_not_found');
    if (parts.length === 2 && method === 'GET') return demoRecord(['todo'], [cloneRecord(todo)]);
    if (parts.length === 2 && method === 'PATCH') {
      const allowed = ['title','notes','done','due_at','due_date','remind_at','priority','project'];
      if (Object.keys(body).some((key: string) => !allowed.includes(key))) throw new HttpFailure(400, 'demo_invalid_input');
      let updated = cloneRecord(todo);
      if (Wire.has(body, 'title')) updated['title'] = nonEmpty(Wire.text(body, 'title'));
      if (Wire.has(body, 'notes')) updated['notes'] = textWithin(Wire.text(body, 'notes'), 20000);
      if (Wire.has(body,'due_at') || Wire.has(body,'due_date')) {
        const at=Wire.text(body,'due_at'), day=Wire.text(body,'due_date');
        if (at && day || at && !Number.isFinite(Date.parse(at)) || day && !/^\d{4}-\d{2}-\d{2}$/.test(day)) throw new HttpFailure(400,'demo_invalid_input');
        updated=omitFields(updated,['due_at','due_date']); if (at) updated['due_at']=at; if (day) updated['due_date']=day;
      }
      if (Wire.has(body,'remind_at')) {
        const at=Wire.text(body,'remind_at'); if (at && !Number.isFinite(Date.parse(at))) throw new HttpFailure(400,'demo_invalid_input');
        updated=omitFields(updated,['remind_at','reminded_at']); if (at) updated['remind_at']=at;
      }
      if (Wire.has(body,'priority')) {
        const priority=Wire.text(body,'priority'); if (!['','normal','low','high'].includes(priority)) throw new HttpFailure(400,'demo_invalid_input');
        updated['priority']=priority==='normal' ? '' : priority;
      }
      if (Wire.has(body,'project')) {
        const slug=Wire.text(body,'project');
        if (slug && !this.knowledgeData.some((row:DemoRecord)=>Wire.text(row,'kind')==='projects' && Wire.text(row,'id')===slug))
          throw new HttpFailure(400,'demo_invalid_input');
        if (slug) updated['project']=slug; else updated=omitFields(updated,['project']);
      }
      if (Wire.has(body, 'done')) {
        if (typeof body['done'] !== 'boolean') throw new HttpFailure(400, 'demo_invalid_input');
        if (body['done']) { updated['done_at'] = '2026-11-11T09:30:00Z'; updated['done_by'] = 'demo'; updated['state'] = 'done'; updated['status'] = 'done'; }
        else {
          updated = omitFields(updated, ['done_at', 'done_by']);
          updated['reopened_at'] = '2026-11-11T09:30:00Z'; updated['state'] = 'not_started'; updated['status'] = 'not_started';
        }
      }
      updated['updated_at'] = '2026-11-11T09:30:00Z'; this.todosData = this.todosData.map((item: DemoRecord) => item === todo ? updated : item);
      return demoRecord(['todo'], [cloneRecord(updated)]);
    }
    if (parts.length === 2 && method === 'DELETE') {
      this.todosData = this.todosData.filter((item: DemoRecord) => item !== todo); return demoRecord(['deleted'], [true]);
    }
    if (parts.length === 3 && parts[2] === 'decisions') {
      const list = this.todoDecisionsData.get(id) || [];
      if (method === 'GET') {
        const includeAll = query['all'] === '1' || query['all'] === 'true';
        const filtered = includeAll ? list : list.filter((d: DemoRecord) => !Wire.text(d, 'superseded_by'));
        return demoRecord(['decisions'], [cloneRecords(filtered)]);
      }
      if (method === 'POST') {
        const question = nonEmpty(Wire.text(body, 'question'), 1000);
        const choice = nonEmpty(Wire.text(body, 'choice'), 1000);
        const reason = textWithin(Wire.text(body, 'reason').trim(), 4000);
        const supersedesId = Wire.text(body, 'supersedes_id').trim();
        const nextId = 'demo-dec-' + (++this.counter);
        const nextList = list.map((entry: DemoRecord) => cloneRecord(entry));
        if (supersedesId) {
          const target = nextList.find((entry: DemoRecord) => Wire.text(entry, 'id') === supersedesId);
          if (!target) throw new HttpFailure(404, 'decision_not_found');
          target['superseded_by'] = nextId;
        }
        const created = demoRecord(
          ['id', 'todo_id', 'question', 'choice', 'reason', 'source', 'source_machine', 'source_session', 'source_message', 'supersedes_id', 'superseded_by', 'created_at'],
          [nextId, id, question, choice, reason, 'manual', '', '', '', supersedesId, '', '2026-11-27T09:15:00Z']
        );
        nextList.push(created);
        this.todoDecisionsData.set(id, nextList);
        return demoRecord(['decision', 'inserted'], [cloneRecord(created), true]);
      }
    }
    if (parts.length === 4 && parts[2] === 'decisions' && method === 'PATCH') {
      const decisionId = parts[3];
      const list = (this.todoDecisionsData.get(id) || []).map((entry: DemoRecord) => cloneRecord(entry));
      const row = list.find((entry: DemoRecord) => Wire.text(entry, 'id') === decisionId);
      if (!row) throw new HttpFailure(404, 'decision_not_found');
      if (!Wire.has(body, 'supersedes_id') || typeof body['supersedes_id'] !== 'string') {
        throw new HttpFailure(400, 'demo_invalid_input');
      }
      const nextSup = Wire.text(body, 'supersedes_id').trim();
      const prevSup = Wire.text(row, 'supersedes_id');
      if (prevSup) {
        const oldTarget = list.find((entry: DemoRecord) => Wire.text(entry, 'id') === prevSup);
        if (oldTarget && Wire.text(oldTarget, 'superseded_by') === decisionId) oldTarget['superseded_by'] = '';
      }
      if (nextSup) {
        const newTarget = list.find((entry: DemoRecord) => Wire.text(entry, 'id') === nextSup);
        if (!newTarget || nextSup === decisionId) throw new HttpFailure(400, 'demo_invalid_input');
        newTarget['superseded_by'] = decisionId;
      }
      row['supersedes_id'] = nextSup;
      this.todoDecisionsData.set(id, list);
      return demoRecord(['decision'], [cloneRecord(row)]);
    }
    if (parts.length === 5 && parts[2] === 'agents' && ['PUT', 'DELETE'].includes(method)) {
      const machine = parts[3], sessionId = parts[4];
      const agent = this.sessionsData.find((item: DemoRecord) => Wire.text(item, 'machine_id') === machine && Wire.text(item, 'session_id') === sessionId);
      if (!agent || machine !== DEMO_MACHINE) throw new HttpFailure(404, 'demo_agent_not_found');
      const rows = Wire.rows(todo, 'agents').filter((item: DemoRecord) => !(Wire.text(item, 'machine_id') === machine && Wire.text(item, 'session_id') === sessionId));
      if (method === 'PUT') rows.push(demoRecord(['machine_id', 'session_id', 'title', 'cwd', 'agent', 'source', 'linked_at'],
        [machine, sessionId, Wire.text(agent, 'title'), Wire.text(agent, 'cwd'), Wire.text(agent, 'launcher'), 'manual', '2026-11-11T09:30:00Z']));
      todo['agents'] = rows; return demoRecord(['todo'], [cloneRecord(todo)]);
    }
    throw new HttpFailure(404, 'demo_unsupported');
  }

  private knowledgeKinds(): string[] { return ['projects', 'chats', 'people', 'docs', 'meetings', 'events', 'recordings']; }

  private searchKnowledge(query: Record<string, string>, method: string): DemoRecord {
    if (method !== 'GET') throw new HttpFailure(404, 'demo_unsupported');
    const needle = lower(nonEmpty(query['q'] || '', 2000));
    const matches = this.knowledgeData.map((entry: DemoRecord) => {
      const body = [Wire.text(entry, 'title'), Wire.text(entry, 'summary'), Wire.text(entry, 'content'), Wire.strings(Wire.object(entry, 'meta'), 'tags').join(' ')].join('\n');
      const lines = body.split('\n').filter((line: string) => line.toLowerCase().includes(needle)).slice(0, 20);
      const lineHits: DemoRecord[] = lines.map((line: string): DemoRecord => demoRecord(['line'], [line]));
      return demoRecord(['entry', 'in_name', 'count', 'hits'],
        [cloneRecord(entry), Wire.text(entry, 'title').toLowerCase().includes(needle), lines.length, lineHits]);
    }).filter((item: DemoRecord) => Wire.bool(item, 'in_name') || Wire.number(item, 'count') > 0);
    if (query['results'] === '1') return demoRecord(['results'], [cloneRecords(matches)]);
    if (query['messages'] === '0') {
      const hits: DemoRecord[] = matches.map((item: DemoRecord): DemoRecord => {
        const entry = Wire.object(item, 'entry');
        return demoRecord(['path', 'line'], [Wire.text(entry, 'kind') + '/' + Wire.text(entry, 'id'),
          Wire.text(Wire.rows(item, 'hits')[0] || {}, 'line', Wire.text(entry, 'title'))]);
      });
      return demoRecord(['hits'], [hits]);
    }
    return demoRecord(['results'], [cloneRecords(matches)]);
  }

  private knowledgeRoute(parts: string[], query: Record<string, string>, method: string, body: DemoRecord): DemoRecord {
    if (parts.length < 2 || !(this.knowledgeKinds().includes(parts[1]) || parts[1] === 'moments')) throw new HttpFailure(404, 'demo_unsupported');
    const kind = parts[1];
    if (kind === 'moments' && parts.length === 3 && method === 'GET' && parts[2] === 'demo-moment-release')
      return demoRecord(['markdown'], ['The sample release checklist was added to Release Desk.']);
    if (parts.length === 2 && method === 'GET') {
      const tag = query['tag'] || '', items = this.knowledgeData.filter((item: DemoRecord) => Wire.text(item, 'kind') === kind &&
        (!tag || Wire.strings(Wire.object(item, 'meta'), 'tags').includes(tag)));
      const tags: string[] = [];
      this.knowledgeData.filter((item: DemoRecord) => Wire.text(item, 'kind') === kind).forEach((item: DemoRecord) => {
        Wire.strings(Wire.object(item, 'meta'), 'tags').forEach((tagValue: string) => { if (!tags.includes(tagValue)) tags.push(tagValue); });
      });
      return demoRecord(['items', 'tags'], [cloneRecords(items), tags]);
    }
    if (parts.length === 2 && method === 'POST') {
      this.ensureRoom(this.knowledgeData);
      const title = nonEmpty(Wire.text(body, 'title')), summary = textWithin(Wire.text(body, 'summary'), 10000);
      const content = textWithin(Wire.text(body, 'content'), MAX_TEXT_BYTES), tags = this.bodyStringArray(body, 'tags');
      const entry = this.knowledgeEntry(kind, 'demo-' + kind + '-' + (++this.counter), title, summary || content.slice(0, 500), content, tags);
      this.knowledgeData.unshift(entry); return demoRecord(['item'], [cloneRecord(entry)]);
    }
    if (parts.length !== 3) throw new HttpFailure(404, 'demo_unsupported');
    const entry = this.knowledgeData.find((item: DemoRecord) => Wire.text(item, 'kind') === kind && Wire.text(item, 'id') === parts[2]);
    if (!entry) throw new HttpFailure(404, 'demo_knowledge_not_found');
    if (method === 'GET') {
      const q = query['q'] || '', lines = q ? Wire.text(entry, 'content').split('\n').filter((line: string) => line.toLowerCase().includes(q.toLowerCase())) : [];
      const matches: DemoRecord[] = lines.map((line: string, index: number): DemoRecord => demoRecord(['line', 'index'], [line, index]));
      const reply = demoRecord(['detail', 'matches', 'agents'], [cloneRecord(entry), matches,
        cloneRecords(this.sessionsData.filter((session: DemoRecord) => Wire.text(session, 'project_id') === Wire.text(entry, 'id')))]);
      if (kind === 'chats' && Wire.text(entry, 'id') === 'demo-chat-notes') {
        reply['inbox'] = [demoRecord(['id', 'title', 'tier', 'status', 'summary', 'updated_at', 'messages'], [
          'demo-inbox-lark', 'Release room', 'action', 'action', 'Can someone review the sample release checklist?', '2026-11-11T08:15:00Z',
          [demoRecord(['day', 'line'], ['2026-11-11', '- 08:15 Mina Example: Can someone review the sample release checklist?'])]
        ])];
      }
      return reply;
    }
    if (method === 'PUT') {
      if (Object.keys(body).some((key: string) => !['tags', 'importance', 'relevance', 'status', 'project_kind'].includes(key))) throw new HttpFailure(400, 'demo_invalid_input');
      const updated = cloneRecord(entry), meta = cloneRecord(Wire.object(entry, 'meta'));
      const tags = Wire.has(body, 'tags') ? this.bodyStringArray(body, 'tags') : [];
      let importance = '', relevance = -1, status = '', projectKind = '';
      if (Wire.has(body, 'importance')) { importance = nonEmpty(Wire.text(body, 'importance'), 2); if (!['P0', 'P1', 'P2', 'P3'].includes(importance)) throw new HttpFailure(400, 'demo_invalid_input'); }
      if (Wire.has(body, 'relevance')) { relevance = Wire.number(body, 'relevance', -1); if (!Number.isInteger(relevance) || relevance < 0 || relevance > 100) throw new HttpFailure(400, 'demo_invalid_input'); }
      if (Wire.has(body, 'status')) { status = Wire.text(body, 'status'); if (!['active', 'paused', 'done', 'ignored'].includes(status)) throw new HttpFailure(400, 'demo_invalid_input'); }
      if (Wire.has(body, 'project_kind')) { projectKind = Wire.text(body, 'project_kind'); if (!['short', 'long'].includes(projectKind)) throw new HttpFailure(400, 'demo_invalid_input'); }
      if (Wire.has(body, 'tags')) { meta['tags'] = tags; updated['tags'] = tags.slice(); }
      if (importance) meta['importance'] = importance;
      if (relevance >= 0) meta['relevance'] = relevance;
      if (status) meta['status'] = status;
      if (projectKind) meta['kind'] = projectKind;
      updated['meta'] = meta; updated['updated_at'] = '2026-11-11T09:30:00Z';
      this.knowledgeData = this.knowledgeData.map((item: DemoRecord) => item === entry ? updated : item);
      return demoRecord([], []);
    }
    throw new HttpFailure(404, 'demo_unsupported');
  }

  private bodyStringArray(body: DemoRecord, key: string): string[] {
    const value = body[key];
    if (value === undefined) return [];
    if (!Array.isArray(value) || (value as Object[]).length > 64 || (value as Object[]).some((item: Object) => typeof item !== 'string' || utf8Bytes(item as string) > 120))
      throw new HttpFailure(400, 'demo_invalid_input');
    return (value as Object[]).map((item: Object) => (item as string).trim().replace(/^#/, '')).filter((item: string, index: number, all: string[]) => !!item && all.indexOf(item) === index);
  }

  private inboxRoute(parts: string[], method: string, body: DemoRecord, operationId: string): DemoRecord {
    if (parts.length === 1 && method === 'GET') return demoRecord(['items'], [cloneRecords(this.inboxData)]);
    if (parts.length < 2) throw new HttpFailure(404, 'demo_inbox_not_found');
    const item = this.inboxData.find((value: DemoRecord) => Wire.text(value, 'id') === parts[1]);
    if (!item) throw new HttpFailure(404, 'demo_inbox_not_found');
    if (parts.length === 2 && method === 'GET') {
      const reply = demoRecord(['item'], [cloneRecord(item)]);
      if (Wire.text(item, 'id') === 'demo-inbox-lark') {
        reply['kb_chat'] = demoRecord(['id', 'path'], ['demo-chat-notes', 'chats']);
      }
      return reply;
    }
    const action = parts[2] || '';
    if (action === 'done' && method === 'POST') {
      if (typeof body['done'] !== 'boolean') throw new HttpFailure(400, 'demo_invalid_input');
      if (body['done']) { item['done'] = true; item['done_at'] = '2026-11-11T09:30:00Z'; item['state'] = 'done'; item['unread'] = false; }
      else {
        const updated = omitFields(item, ['done_at']); updated['done'] = false; updated['state'] = 'idle';
        this.inboxData = this.inboxData.map((current: DemoRecord) => current === item ? updated : current);
        return cloneRecord(updated);
      }
      return cloneRecord(item);
    }
    if (action === 'reply' && method === 'POST') return this.replyInbox(item, body, operationId);
    if (action === 'handoff' && method === 'POST') return this.handoffInbox(item, body, operationId);
    if (action === 'retry' && method === 'POST') {
      item['now'] = 'handling';
      item['handling'] = demoRecord(['state', 'owner', 'error'], ['handling', DEMO_MANAGER, '']);
      return demoRecord(['item'], [cloneRecord(item)]);
    }
    throw new HttpFailure(404, 'demo_unsupported');
  }

  private replyInbox(item: DemoRecord, body: DemoRecord, operationId: string): DemoRecord {
    const text = nonEmpty(Wire.text(body, 'text'), MAX_TEXT_BYTES), clientId = nonEmpty(Wire.text(body, 'client_id', operationId), 200);
    if (operationId && operationId !== clientId) throw new HttpFailure(400, 'demo_invalid_input');
    const cached = this.operationResults.get(clientId); if (cached) return cloneRecord(cached);
    if (Wire.text(item, 'source') === 'mail') {
      const target = Wire.object(item, 'reply_target');
      if (Wire.number(body, 'expected_uid', -1) !== Wire.number(target, 'uid') || Wire.text(body, 'expected_version') !== Wire.text(target, 'version'))
        throw new HttpFailure(409, 'mail_reply_target_changed');
    }
    this.appendInboxReply(item, text, clientId);
    const version = Wire.text(item, 'version'); item['version'] = version + '-reply';
    const target = Wire.object(item, 'reply_target');
    if (Wire.has(target, 'version')) target['version'] = Wire.text(target, 'version') + '-reply';
    item['reply_target'] = target;
    const updated = cloneRecord(item); this.rememberOperation(clientId, updated); return updated;
  }

  private appendInboxReply(item: DemoRecord, text: string, clientId: string, threadRoot: string = '', replyTo: string = ''): void {
    const source = Wire.text(item, 'source');
    if (source === 'lark') {
      const message = demoRecord(['id', 'position', 'sender', 'sender_name', 'text', 'mine', 'state', 'can_reply', 'thread_kind', 'client_id', 'reactions'],
        ['demo-lark-message-' + (++this.messageSequence), String(1000 + this.messageSequence),
          demoRecord(['id', 'name'], ['demo-you', 'Demo user']), 'Demo user', text, true, 'read', true, 'message', clientId, []]);
      if (replyTo) message['reply_to'] = replyTo;
      if (threadRoot) message['thread_root'] = threadRoot;
      this.larkMessages.push(message);
      this.larkMessages = this.larkMessages.slice(-MAX_TRANSCRIPT_ITEMS);
      this.rememberOperation('messaging:' + clientId,
        demoRecord(['text', 'reply_to', 'thread_root'], [text, replyTo, threadRoot]));
    }
    item['summary'] = 'Demo reply: ' + text.slice(0, 160); item['last_reply'] = demoRecord(['client_id', 'text'], [clientId, text]);
    item['unread'] = false; if (Wire.text(item, 'state') === 'unread') item['state'] = 'idle';
  }

  private handoffInbox(item: DemoRecord, body: DemoRecord, operationId: string): DemoRecord {
    const text = nonEmpty(Wire.text(body, 'text'), MAX_TEXT_BYTES), clientId = nonEmpty(Wire.text(body, 'client_id', operationId), 200);
    if (operationId && operationId !== clientId) throw new HttpFailure(400, 'demo_invalid_input');
    const cached = this.operationResults.get(clientId); if (cached) return cloneRecord(cached);
    this.ensureRoom(this.conversationsData);
    const sessionId = 'demo-inbox-followup-' + (++this.counter), title = 'Follow up: ' + Wire.text(item, 'title', 'Inbox item');
    const capabilities = demoRecord(['read', 'send', 'approve', 'interrupt', 'terminal', 'close', 'rename'],
      [true, true, true, true, true, true, true]);
    const session = demoRecord(['id', 'session_id', 'machine_id', 'manager', 'title', 'main', 'kind', 'status', 'state', 'source_kind',
      'cwd', 'repo_root', 'capabilities'],
      [sessionId, sessionId, DEMO_MACHINE, DEMO_MANAGER, title, false, 'recent', 'working', 'working', 'live',
        '/demo/ReleaseDesk', '/demo/ReleaseDesk', capabilities]);
    this.conversationsData.push(session); this.transcripts.set(this.transcriptKey(DEMO_MACHINE, sessionId), [
      this.item('user', 'Follow up on “' + Wire.text(item, 'title') + '”: ' + text, clientId),
      this.item('assistant', 'This follow-up conversation is local to the demo.')
    ]);
    const handoffs = Wire.rows(item, 'handoffs').concat([demoRecord(['machine_id', 'session_id', 'created_at'],
      [DEMO_MACHINE, sessionId, '2026-11-11T09:30:00Z'])]);
    item['handoffs'] = handoffs;
    const result = demoRecord(['item', 'session'], [cloneRecord(item), demoRecord(['machine_id', 'session_id'], [DEMO_MACHINE, sessionId])]);
    this.rememberOperation(clientId, result); return cloneRecord(result);
  }

  private messaging(parts: string[], query: Record<string, string>, method: string, body: DemoRecord, operationId: string): DemoRecord {
    if (parts.length === 1 && method === 'GET') {
      const sources: DemoRecord[] = [demoRecord(['id', 'name', 'capabilities'], ['lark', 'Feishu demo', ['accounts', 'threads', 'topics']])];
      return demoRecord(['sources'], [sources]);
    }
    if (parts.length < 2 || parts[1] !== 'lark') throw new HttpFailure(404, 'demo_unsupported');
    const account = query['account'] || '';
    if (account && account !== DEMO_LARK_ACCOUNT) throw new HttpFailure(409, 'account_changed');
    const rest = parts.slice(2);
    if (rest.length === 1 && rest[0] === 'accounts' && method === 'GET') {
      const accounts: DemoRecord[] = [demoRecord(['id', 'name', 'email'], [DEMO_LARK_ACCOUNT, 'Demo Team', 'team@example.test'])];
      return demoRecord(['accounts', 'default'], [accounts, DEMO_LARK_ACCOUNT]);
    }
    if (rest.length === 1 && rest[0] === 'status' && method === 'GET')
      return demoRecord(['account', 'name', 'configured', 'connected', 'signed_in'], [DEMO_LARK_ACCOUNT, 'Demo Team', true, true, true]);
    if (rest.length === 1 && rest[0] === 'me' && method === 'GET')
      return demoRecord(['account', 'user_id', 'name'], [DEMO_LARK_ACCOUNT, 'demo-user', 'Demo user']);
    if (rest.length === 3 && rest[0] === 'conversations' && rest[1] === DEMO_LARK_CONVERSATION && rest[2] === 'messages') {
      if (method === 'GET') return demoRecord(['account', 'messages', 'topic', 'has_older', 'older_cursor'],
        [DEMO_LARK_ACCOUNT, cloneRecords(this.larkMessages.filter((item: DemoRecord) => !Wire.text(item, 'thread_root'))), false, false, '']);
      if (method === 'POST') {
        const text = nonEmpty(Wire.text(body, 'text'), MAX_TEXT_BYTES), clientId = nonEmpty(Wire.text(body, 'client_id', operationId), 200);
        const replyTo = Wire.text(body, 'reply_to');
        if (Wire.text(body, 'expect_user') !== 'demo-user') throw new HttpFailure(403, 'unknown_sender');
        if (operationId && clientId !== operationId) throw new HttpFailure(400, 'demo_invalid_input');
        if (Wire.has(body, 'reply_to') && !replyTo || Wire.has(body, 'thread') && typeof body['thread'] !== 'boolean')
          throw new HttpFailure(400, 'demo_invalid_input');
        const thread = Wire.bool(body, 'thread');
        if (thread && !replyTo) throw new HttpFailure(400, 'demo_invalid_input');
        let threadRoot = '';
        if (replyTo) {
          const parent = this.larkMessages.find((item: DemoRecord) => Wire.text(item, 'id') === replyTo);
          if (!parent) throw new HttpFailure(409, 'reply_target_changed');
          if (!Wire.bool(parent, 'can_reply', true)) throw new HttpFailure(409, 'reply_target_changed');
          if (thread) threadRoot = Wire.text(parent, 'thread_root') || Wire.text(parent, 'id');
        }
        const cached = this.operationResults.get('messaging:' + clientId);
        if (cached) {
          if (Wire.text(cached, 'text') !== text || Wire.text(cached, 'reply_to') !== replyTo || Wire.text(cached, 'thread_root') !== threadRoot)
            throw new HttpFailure(409, 'demo_client_id_conflict');
          return demoRecord(['state'], ['done']);
        }
        const previous = this.larkMessages.find((item: DemoRecord) => Wire.text(item, 'client_id') === clientId);
        if (previous) {
          if (Wire.text(previous, 'text') !== text || Wire.text(previous, 'reply_to') !== replyTo || Wire.text(previous, 'thread_root') !== threadRoot)
            throw new HttpFailure(409, 'demo_client_id_conflict');
          this.rememberOperation('messaging:' + clientId,
            demoRecord(['text', 'reply_to', 'thread_root'], [text, replyTo, threadRoot]));
          return demoRecord(['state'], ['done']);
        }
        this.appendInboxReply(this.inboxData[0], text, clientId, threadRoot, replyTo);
        return demoRecord(['state'], ['done']);
      }
    }
    if (rest.length === 3 && rest[0] === 'conversations' && rest[1] === DEMO_LARK_CONVERSATION && rest[2] === 'read' && method === 'POST') {
      const ids = this.bodyStringArray(body, 'message_ids'), position = Wire.text(body, 'position');
      if (!position || ids.length > 100) throw new HttpFailure(400, 'demo_invalid_input');
      this.larkMessages = this.larkMessages.map((message: DemoRecord): DemoRecord => {
        if (!ids.includes(Wire.text(message, 'id'))) return message;
        const updated = cloneRecord(message); updated['state'] = 'read'; return updated;
      });
      this.inboxData[0]['unread'] = false; if (Wire.text(this.inboxData[0], 'state') === 'unread') this.inboxData[0]['state'] = 'idle';
      return demoRecord(['account', 'read'], [DEMO_LARK_ACCOUNT, true]);
    }
    if (rest.length === 2 && rest[0] === 'messages' && method === 'GET') {
      const message = this.larkMessages.find((item: DemoRecord) => Wire.text(item, 'id') === rest[1]);
      if (!message) throw new HttpFailure(404, 'demo_message_not_found');
      return demoRecord(['account', 'message'], [DEMO_LARK_ACCOUNT, cloneRecord(message)]);
    }
    if (rest.length === 3 && rest[0] === 'messages' && rest[2] === 'thread' && method === 'GET') return this.larkThread(rest[1]);
    throw new HttpFailure(404, 'demo_unsupported');
  }

  private larkThread(rootId: string): DemoRecord {
    const root = this.larkMessages.find((item: DemoRecord) => Wire.text(item, 'id') === rootId && !Wire.text(item, 'thread_root'));
    if (!root) throw new HttpFailure(404, 'demo_message_not_found');
    const messages = [root].concat(this.larkMessages.filter((item: DemoRecord) => Wire.text(item, 'thread_root') === rootId));
    return demoRecord(['account', 'root', 'messages', 'topic', 'has_older', 'older_cursor'],
      [DEMO_LARK_ACCOUNT, demoRecord(['id'], [rootId]), cloneRecords(messages), false, false, '']);
  }

  private legacyLark(parts: string[], query: Record<string, string>, method: string, body: DemoRecord): DemoRecord {
    if (query['ol_account'] && query['ol_account'] !== DEMO_LARK_ACCOUNT) throw new HttpFailure(409, 'account_changed');
    if (parts.length === 4 && parts[1] === 'conversations' && parts[3] === 'messages' && method === 'GET')
      return demoRecord(['messages', 'topic', 'has_older'],
        [cloneRecords(this.larkMessages.filter((item: DemoRecord) => !Wire.text(item, 'thread_root'))), false, false]);
    if (parts.length === 4 && parts[1] === 'messages' && parts[3] === 'thread' && method === 'GET') return this.larkThread(parts[2]);
    if (parts.length === 4 && parts[1] === 'conversations' && parts[3] === 'read' && method === 'POST') {
      const ids = this.bodyStringArray(body, 'message_ids');
      this.larkMessages = this.larkMessages.map((message: DemoRecord): DemoRecord => {
        if (!ids.includes(Wire.text(message, 'id'))) return message;
        const updated = cloneRecord(message); updated['state'] = 'read'; return updated;
      });
      this.inboxData[0]['unread'] = false; this.inboxData[0]['state'] = 'idle'; return demoRecord(['read'], [true]);
    }
    throw new HttpFailure(404, 'demo_unsupported');
  }

  private mail(parts: string[], query: Record<string, string>, method: string, body: DemoRecord): DemoRecord {
    if (parts.length === 2 && parts[1] === 'accounts' && method === 'GET') {
      const accounts: DemoRecord[] = [demoRecord(['id', 'name', 'email'], [DEMO_MAIL_ACCOUNT, 'Demo Mailbox', 'inbox@example.test'])];
      return demoRecord(['accounts'], [accounts]);
    }
    if (parts.length < 3 || parts[1] !== 'messages' || parts[2] !== DEMO_MAIL_ACCOUNT) throw new HttpFailure(404, 'demo_unsupported');
    const uid = Number(parts[3]), message = this.mailData.find((item: DemoRecord) => Wire.number(item, 'uid') === uid);
    if (!message || query['mailbox'] && query['mailbox'] !== Wire.text(message, 'mailbox')) throw new HttpFailure(404, 'demo_mail_not_found');
    if (parts.length === 4 && method === 'GET') return demoRecord(['message'], [cloneRecord(message)]);
    if (parts.length === 5 && parts[4] === 'flags' && method === 'POST') {
      if (Wire.text(body, 'mailbox', 'INBOX') !== Wire.text(message, 'mailbox') || typeof body['seen'] !== 'boolean') throw new HttpFailure(400, 'demo_invalid_input');
      message['seen'] = body['seen'];
      if (body['seen']) { const item = this.inboxData.find((value: DemoRecord) => Wire.text(value, 'source') === 'mail'); if (item) { item['state'] = 'idle'; item['unread'] = false; } }
      return demoRecord(['message'], [cloneRecord(message)]);
    }
    throw new HttpFailure(501, 'demo_unsupported');
  }

  private connectorsRoute(parts: string[], query: Record<string, string>, method: string, body: DemoRecord): DemoRecord {
    if (parts.length < 3 || parts[2] !== 'thread') throw new HttpFailure(404, 'demo_unsupported');
    const connector = parts[1];
    if (parts.length === 3 && method === 'GET') {
      const threadId = query['thread'] || '';
      if (!threadId) throw new HttpFailure(400, 'demo_invalid_input');
      const entry = this.connectorThreads.get(connector + ':' + threadId);
      if (!entry) throw new HttpFailure(404, 'demo_thread_not_found');
      const all = Wire.rows(entry, 'messages');
      const limitRaw = Number(query['limit'] || '30');
      const limit = Number.isFinite(limitRaw) && limitRaw > 0 ? Math.min(100, Math.floor(limitRaw)) : 30;
      const before = query['before'] || '';
      let end = all.length;
      if (before) {
        const idx = all.findIndex((m: DemoRecord) => Wire.text(m, 'id') === before);
        end = idx >= 0 ? idx : all.length;
      }
      // Demo slices at most 3 items on initial load so Show Earlier Messages pagination is testable in Demo.
      const pageSize = before ? limit : Math.min(limit, 3);
      const start = Math.max(0, end - pageSize);
      const slice = cloneRecords(all.slice(start, end));
      const nextBefore = start > 0 && slice.length > 0 ? Wire.text(slice[0], 'id') : '';
      const reply = demoRecord(['chat', 'messages'], [cloneRecord(Wire.object(entry, 'chat')), slice]);
      if (nextBefore) reply['before'] = nextBefore;
      return reply;
    }
    if (parts.length === 4 && parts[3] === 'reply' && method === 'POST') {
      const threadId = Wire.text(body, 'thread');
      const action = Wire.text(body, 'action');
      const text = nonEmpty(Wire.text(body, 'text'), MAX_TEXT_BYTES);
      const replyTo = Wire.text(body, 'reply_to');
      const entry = this.connectorThreads.get(connector + ':' + threadId);
      if (!entry) throw new HttpFailure(404, 'demo_thread_not_found');
      const chat = Wire.object(entry, 'chat');
      if (!Wire.text(chat, 'reply') || Wire.text(chat, 'reply') !== action) {
        throw new HttpFailure(403, 'declined');
      }
      const msgs = Wire.rows(entry, 'messages');
      const msg = demoRecord(['id', 'at', 'sender', 'mine', 'event', 'text'], [
        'gh-reply-' + (++this.messageSequence),
        '2026-11-27T09:00:00Z',
        demoRecord(['id', 'name'], ['demo-you', 'Demo user']),
        true,
        false,
        text
      ]);
      if (replyTo) {
        const target = msgs.find((m: DemoRecord) => Wire.text(m, 'id') === replyTo);
        msg['reply_to'] = demoRecord(['id', 'from', 'text'], [
          replyTo,
          target ? Wire.text(Wire.object(target, 'sender'), 'name') : '',
          target ? Wire.text(target, 'text') : ''
        ]);
      }
      msgs.push(msg);
      entry['messages'] = msgs;
      const inboxItem = this.inboxData.find((it: DemoRecord) => Wire.text(Wire.object(it, 'connector'), 'thread') === threadId);
      if (inboxItem) {
        inboxItem['summary'] = 'Demo reply: ' + text.slice(0, 120);
        inboxItem['unread'] = false;
      }
      return demoRecord(['ok'], [true]);
    }
    throw new HttpFailure(404, 'demo_unsupported');
  }

  private recomputeDemoTopicCounts(board: DemoRecord): void {
    const topics = Wire.rows(board, 'topics');
    let needs = 0;
    let handed = 0;
    let resolved = 0;
    for (const t of topics) {
      const s = Wire.text(t, 'status');
      if (s === 'needs_action') needs++;
      else if (s === 'handed_off') handed++;
      else if (s === 'resolved') resolved++;
    }
    board['counts'] = demoRecord(['needs_action', 'handed_off', 'resolved', 'total'], [needs, handed, resolved, topics.length]);
    board['version'] = Wire.number(board, 'version', 1) + 1;
    board['updated_at'] = new Date().toISOString();
  }

  private demoTopicsRead(convId: string, method: string): DemoRecord {
    if (method !== 'GET') throw new HttpFailure(405, 'demo_unsupported');
    let board = this.conversationTopicsData.get(convId);
    if (!board) {
      board = demoRecord(
        ['logical_conversation_id', 'goal', 'version', 'freshness', 'persistent', 'updated_at', 'counts', 'topics'],
        [convId, '', 1, 'fresh', false, '2026-11-27T09:00:00Z', demoRecord(['needs_action', 'handed_off', 'resolved', 'total'], [0, 0, 0, 0]), []]
      );
      this.conversationTopicsData.set(convId, board);
    }
    return demoRecord(['capability', 'board', 'labels'], [
      'available',
      cloneRecord(board),
      demoRecord(['needs_action', 'handed_off', 'resolved'], ['Needs action', 'Handed off', 'Resolved'])
    ]);
  }

  private demoAddTopic(convId: string, body: DemoRecord): DemoRecord {
    if (!this.findChat(DEMO_MACHINE, convId)) throw new HttpFailure(404, 'conversation_topics_not_found');
    let board = this.conversationTopicsData.get(convId);
    if (!board) {
      this.demoTopicsRead(convId, 'GET');
      board = this.conversationTopicsData.get(convId)!;
    }
    const expected = Wire.number(body, 'expected_version', -1);
    if (expected !== Wire.number(board, 'version', 0)) throw new HttpFailure(409, 'conversation_topics_conflict');
    const title = nonEmpty(Wire.text(body, 'title'), 240);
    const status = Wire.text(body, 'status', 'needs_action');
    const resolution = Wire.text(body, 'resolution').trim();
    if (status === 'resolved' && !resolution) throw new HttpFailure(400, 'demo_invalid_input');
    const topics = Wire.rows(board, 'topics');
    topics.push(demoRecord(
      ['id', 'title', 'status', 'resolution', 'source_state', 'user_override', 'updated_at'],
      ['demo-topic-' + (++this.counter), title, status, resolution, 'unknown', true, new Date().toISOString()]
    ));
    board['topics'] = topics;
    this.recomputeDemoTopicCounts(board);
    return this.demoTopicsRead(convId, 'GET');
  }

  private demoPatchTopic(convId: string, itemId: string, body: DemoRecord): DemoRecord {
    const board = this.conversationTopicsData.get(convId);
    if (!board) throw new HttpFailure(404, 'conversation_topics_not_found');
    const expected = Wire.number(body, 'expected_version', -1);
    if (expected !== Wire.number(board, 'version', 0)) throw new HttpFailure(409, 'conversation_topics_conflict');
    const topics = Wire.rows(board, 'topics');
    const idx = topics.findIndex((t: DemoRecord) => Wire.text(t, 'id') === itemId);
    if (idx < 0) throw new HttpFailure(404, 'conversation_topics_not_found');
    if (Wire.bool(body, 'deleted')) {
      topics.splice(idx, 1);
    } else {
      const next = cloneRecord(topics[idx]);
      if (Wire.has(body, 'status')) next['status'] = Wire.text(body, 'status');
      if (Wire.has(body, 'resolution')) next['resolution'] = Wire.text(body, 'resolution');
      if (Wire.has(body, 'title')) next['title'] = Wire.text(body, 'title');
      next['user_override'] = true;
      next['updated_at'] = new Date().toISOString();
      topics[idx] = next;
    }
    board['topics'] = topics;
    this.recomputeDemoTopicCounts(board);
    return this.demoTopicsRead(convId, 'GET');
  }

  private demoCloseSpace(body: DemoRecord): DemoRecord {
    const undoToken = Wire.text(body, 'undo_token');
    if (undoToken) {
      const ids = this.spaceCloseUndoArchive.get(undoToken) || [];
      this.spaceCloseUndoArchive.delete(undoToken);
      const restored: string[] = [];
      for (const s of this.sessionsData) {
        if (ids.includes(Wire.text(s, 'session_id'))) {
          s['archived'] = false;
          restored.push(Wire.text(s, 'session_id'));
        }
      }
      return demoRecord(['restored', 'failed'], [restored, []]);
    }
    const token = Wire.text(body, 'token');
    if (token) {
      const rawIds = this.spaceCloseUndoArchive.get('pending:' + token) || [];
      this.spaceCloseUndoArchive.delete('pending:' + token);
      const nextUndo = 'demo-undo-' + (++this.counter);
      const agents: DemoRecord[] = [];
      const archivedIds: string[] = [];
      for (const s of this.sessionsData) {
        const sid = Wire.text(s, 'session_id');
        if (rawIds.includes(sid)) {
          s['archived'] = true;
          archivedIds.push(sid);
          agents.push(demoRecord(['session_id', 'title', 'outcome', 'archived'], [sid, Wire.text(s, 'title'), 'closed', true]));
        }
      }
      this.spaceCloseUndoArchive.set(nextUndo, archivedIds);
      return demoRecord(['agents', 'undo_token'], [agents, nextUndo]);
    }
    const requested = this.bodyStringArray(body, 'sessions');
    const agents: DemoRecord[] = [];
    const matchedIds: string[] = [];
    for (const s of this.sessionsData) {
      const sid = Wire.text(s, 'session_id');
      if (!requested.length || requested.includes(sid)) {
        const busy = Wire.text(s, 'state') === 'working';
        agents.push(demoRecord(
          ['session_id', 'title', 'outcome', 'archived', 'reason'],
          [sid, Wire.text(s, 'title'), busy ? 'blocked' : 'close', false, busy ? 'Agent is working' : '']
        ));
        if (requested.includes(sid)) matchedIds.push(sid);
      }
    }
    const ready = agents.every((a: DemoRecord) => Wire.text(a, 'outcome') !== 'blocked');
    const previewToken = 'demo-close-' + (++this.counter);
    if (ready) this.spaceCloseUndoArchive.set('pending:' + previewToken, matchedIds);
    const ws = demoRecord(['workspace_id', 'kind', 'action', 'worktree', 'branch', 'dirty'], ['demo-ws-release', 'herdr', 'close', false, 'main', 0]);
    return demoRecord(['ready', 'token', 'agents', 'workspace'], [ready, ready ? previewToken : '', agents, ws]);
  }

  private resetModelProfilesAndLaunchers(): void {
    this.modelProfilesRevision = 1;
    this.activeModelProfileId = 'performance';
    this.modelProfileRollbacks = [];
    this.modelProfileEvents = [];
    this.livePurposeBindings = new Map();
    this.livePurposeBindings.set('assistant', demoRecord(['provider', 'model', 'effort'], ['launcher.claude', 'claude-opus-4-5', 'high']));
    this.livePurposeBindings.set('agent.new', demoRecord(['provider', 'model', 'effort'], ['launcher.claude', 'claude-sonnet-4-5', 'medium']));
    this.livePurposeBindings.set('kb', demoRecord(['provider', 'model'], ['launcher.jv_glm', 'glm-5']));
    this.liveLauncherModels = new Map();
    this.liveLauncherModels.set('jv_glm', demoRecord(['model', 'small_model'], ['glm-5', 'glm-4.5-air']));

    this.modelProfilesData = [
      demoRecord(
        ['id', 'name', 'description', 'purposes', 'launchers', 'tiers', 'purposes_resolved', 'tiers_resolved', 'updated_at'],
        [
          'performance',
          'Performance',
          'Full capability models for architecture and complex reviews',
          demoRecord(
            ['assistant', 'agent.new', 'kb'],
            [
              demoRecord(['provider', 'model', 'effort'], ['launcher.claude', 'claude-opus-4-5', 'high']),
              demoRecord(['provider', 'model', 'effort'], ['launcher.claude', 'claude-sonnet-4-5', 'medium']),
              demoRecord(['provider', 'model'], ['launcher.jv_glm', 'glm-5'])
            ]
          ),
          demoRecord(['jv_glm'], [demoRecord(['model', 'small_model'], ['glm-5', 'glm-4.5-air'])]),
          demoRecord(
            ['core', 'dev'],
            [
              demoRecord(['launcher', 'model', 'effort', 'description'], ['claude', 'claude-opus-4-5', 'high', 'Core design & implementation']),
              demoRecord(['launcher', 'model', 'effort', 'description'], ['claude', 'claude-sonnet-4-5', 'medium', 'Daily development & debugging'])
            ]
          ),
          demoRecord(
            ['assistant', 'agent.new', 'kb'],
            [
              demoRecord(['provider', 'provider_name', 'model', 'effort'], ['launcher.claude', 'Claude Code', 'claude-opus-4-5', 'high']),
              demoRecord(['provider', 'provider_name', 'model', 'effort'], ['launcher.claude', 'Claude Code', 'claude-sonnet-4-5', 'medium']),
              demoRecord(['provider', 'provider_name', 'model'], ['launcher.jv_glm', 'Zhipu GLM', 'glm-5'])
            ]
          ),
          demoRecord(
            ['core', 'dev'],
            [
              demoRecord(['provider', 'provider_name', 'model', 'effort'], ['launcher.claude', 'Claude Code', 'claude-opus-4-5', 'high']),
              demoRecord(['provider', 'provider_name', 'model', 'effort'], ['launcher.claude', 'Claude Code', 'claude-sonnet-4-5', 'medium'])
            ]
          ),
          '2026-12-03T08:00:00Z'
        ]
      ),
      demoRecord(
        ['id', 'name', 'description', 'purposes', 'launchers', 'tiers', 'purposes_resolved', 'tiers_resolved', 'updated_at'],
        [
          'economy',
          'Economy',
          'Fast, lightweight models for routine tasks',
          demoRecord(
            ['assistant', 'agent.new', 'kb'],
            [
              demoRecord(['provider', 'model', 'effort'], ['launcher.jv_glm', 'glm-5', 'medium']),
              demoRecord(['provider', 'model', 'effort'], ['launcher.jv_glm', 'glm-4.5-air', 'low']),
              demoRecord(['provider', 'model'], ['launcher.jv_glm', 'glm-4.5-air'])
            ]
          ),
          demoRecord(['jv_glm'], [demoRecord(['model', 'small_model'], ['glm-4.5-air', ''])]),
          demoRecord(
            ['core', 'dev'],
            [
              demoRecord(['launcher', 'model', 'effort', 'speed', 'description'], ['jv_glm', 'glm-5', 'medium', 'fast', 'Fast primary coding']),
              demoRecord(['launcher', 'model', 'effort', 'description'], ['jv_glm', 'glm-4.5-air', 'low', 'Lightweight lookups'])
            ]
          ),
          demoRecord(
            ['assistant', 'agent.new', 'kb'],
            [
              demoRecord(['provider', 'provider_name', 'model', 'effort'], ['launcher.jv_glm', 'Zhipu GLM', 'glm-5', 'medium']),
              demoRecord(['provider', 'provider_name', 'model', 'effort'], ['launcher.jv_glm', 'Zhipu GLM', 'glm-4.5-air', 'low']),
              demoRecord(['provider', 'provider_name', 'model'], ['launcher.jv_glm', 'Zhipu GLM', 'glm-4.5-air'])
            ]
          ),
          demoRecord(
            ['core', 'dev'],
            [
              demoRecord(['provider', 'provider_name', 'model', 'effort'], ['launcher.jv_glm', 'Zhipu GLM', 'glm-5', 'medium']),
              demoRecord(['provider', 'provider_name', 'model', 'effort'], ['launcher.jv_glm', 'Zhipu GLM', 'glm-4.5-air', 'low'])
            ]
          ),
          '2026-12-03T08:05:00Z'
        ]
      )
    ];

    this.launcherSecretFlags = new Map();
    this.launcherSecretFlags.set('jv_glm', demoRecord(['has_key', 'has_headers', 'has_env'], [true, false, false]));

    this.launchersData = [
      demoRecord(
        ['name', 'display_name', 'source', 'kind', 'api', 'agent', 'base_url', 'model', 'small_model', 'auth', 'has_key', 'has_headers', 'has_env', 'share', 'delivery', 'own_service', 'machines', 'models'],
        [
          'jv_glm', 'Zhipu GLM', 'persona', 'launcher', 'messages', 'claude',
          'https://open.bigmodel.cn/api/anthropic', 'glm-5', 'glm-4.5-air', 'api_key',
          true, false, false, 'all', 'on_demand', 'skip', [DEMO_MACHINE],
          [
            demoRecord(['id', 'name', 'context_window', 'efforts', 'default_effort'], ['glm-5', 'GLM-5', 200000, ['low', 'medium', 'high'], 'high']),
            demoRecord(['id', 'name', 'context_window'], ['glm-4.5-air', 'GLM-4.5 Air', 128000])
          ]
        ]
      ),
      demoRecord(
        ['name', 'source', 'rc_files', 'base_url', 'model', 'machines', 'hidden', 'definitions', 'details'],
        [
          'cc_work', 'zshrc', ['~/.zshrc'], 'https://relay.example.test', 'claude-sonnet-4-5', [DEMO_MACHINE], false,
          demoRecord([DEMO_MACHINE], ['cc_work() {\n  export ANTHROPIC_API_KEY="•••"\n  claude --model claude-sonnet-4-5 "$@"\n}']),
          demoRecord([DEMO_MACHINE], [demoRecord(
            ['agent', 'base_url', 'auth', 'models'],
            ['claude', 'https://relay.example.test', 'api_key', [demoRecord(['role', 'env', 'model'], ['default', 'ANTHROPIC_MODEL', 'claude-sonnet-4-5'])]]
          )])
        ]
      ),
      demoRecord(
        ['name', 'source', 'rc_files', 'model', 'machines', 'hidden'],
        ['cc_old', 'zshrc', ['~/.bashrc'], 'claude-3-5-haiku', [DEMO_MACHINE], true]
      ),
      demoRecord(
        ['name', 'source', 'model', 'machines', 'hidden', 'definitions'],
        [
          'claude-team', 'path', 'claude-opus-4-5', [DEMO_MACHINE], false,
          demoRecord([DEMO_MACHINE], ['#!/bin/sh\nexport ANTHROPIC_AUTH_TOKEN="•••"\nexec claude "$@"'])
        ]
      ),
      demoRecord(
        ['name', 'source', 'machines', 'versions'],
        ['claude', 'builtin', [DEMO_MACHINE], demoRecord([DEMO_MACHINE], ['2.1.12'])]
      )
    ];

    this.launcherSyncData = [
      demoRecord(['machine', 'name', 'state', 'shell', 'rc_file', 'synced_at'], [DEMO_MACHINE, 'My Mac', 'ok', 'zsh', '~/.zshrc', '2026-12-03T09:00:00Z'])
    ];

    this.launcherPresetsData = [
      demoRecord(
        ['id', 'plugin', 'name', 'display_name', 'description', 'kind', 'api', 'base_url', 'model', 'auth', 'signup_url', 'key_hint', 'models'],
        [
          'builtin/zhipu', 'builtin', 'Zhipu GLM', 'Zhipu GLM', 'GLM Coding Plan and API models', 'launcher', 'messages',
          'https://open.bigmodel.cn/api/anthropic', 'glm-5', 'api_key', 'https://open.bigmodel.cn',
          'Paste API key from open.bigmodel.cn',
          [demoRecord(['id', 'name'], ['glm-5', 'GLM-5']), demoRecord(['id', 'name'], ['glm-4.5-air', 'GLM-4.5 Air'])]
        ]
      ),
      demoRecord(
        ['id', 'plugin', 'name', 'display_name', 'description', 'kind', 'api', 'base_url', 'model', 'auth', 'signup_url', 'key_hint', 'models'],
        [
          'builtin/deepseek', 'builtin', 'DeepSeek', 'DeepSeek', 'DeepSeek Anthropic-compatible endpoint', 'launcher', 'messages',
          'https://api.deepseek.com/anthropic', 'deepseek-chat', 'bearer', 'https://platform.deepseek.com',
          'Paste API key from platform.deepseek.com',
          [demoRecord(['id', 'name'], ['deepseek-chat', 'DeepSeek Chat']), demoRecord(['id', 'name'], ['deepseek-reasoner', 'DeepSeek Reasoner'])]
        ]
      ),
      demoRecord(
        ['id', 'plugin', 'name', 'display_name', 'description', 'kind', 'api', 'base_url', 'model', 'auth', 'signup_url', 'key_hint', 'models'],
        [
          'builtin/anthropic', 'builtin', 'Anthropic', 'Anthropic', 'Official Anthropic Messages API', 'launcher', 'messages',
          'https://api.anthropic.com', 'claude-sonnet-4-5', 'api_key', 'https://console.anthropic.com',
          'Paste API key from console.anthropic.com',
          [demoRecord(['id', 'name'], ['claude-sonnet-4-5', 'Claude Sonnet 4.5']), demoRecord(['id', 'name'], ['claude-opus-4-5', 'Claude Opus 4.5'])]
        ]
      )
    ];
  }

  private hasForbiddenProfileCredentialKey(obj: DemoRecord): boolean {
    const forbidden = ['api_key', 'key', 'key_sealed', 'headers', 'headers_sealed', 'env', 'env_sealed', 'base_url', 'token', 'secret', 'password'];
    for (const k of Object.keys(obj)) {
      if (forbidden.includes(k)) return true;
      const v = obj[k];
      if (v !== null && typeof v === 'object' && !Array.isArray(v)) {
        if (this.hasForbiddenProfileCredentialKey(v as DemoRecord)) return true;
      }
    }
    return false;
  }

  private computeDemoProfileChanges(profile: DemoRecord): string[] {
    const changes: string[] = [];
    const purposes = Wire.object(profile, 'purposes');
    for (const catId of Object.keys(purposes).sort()) {
      const target = Wire.object(purposes, catId);
      const live = this.livePurposeBindings.get(catId) || {};
      const keys = ['provider', 'model', 'effort', 'permission_mode'];
      const differs = keys.some((k: string): boolean => Wire.text(target, k) !== Wire.text(live, k));
      if (differs) changes.push(catId);
    }
    const launchers = Wire.object(profile, 'launchers');
    const fields = ['model', 'small_model', 'subagent_model', 'opus_model', 'sonnet_model', 'haiku_model', 'fable_model', 'effort'];
    for (const lname of Object.keys(launchers).sort()) {
      const target = Wire.object(launchers, lname);
      const live = this.liveLauncherModels.get(lname) || {};
      for (const f of fields) {
        if (Wire.has(target, f) && Wire.text(target, f) !== Wire.text(live, f)) {
          changes.push(lname + '.' + f);
        }
      }
    }
    return changes;
  }

  private demoModelProfilesCatalog(): DemoRecord {
    const views: DemoRecord[] = this.modelProfilesData.map((p: DemoRecord): DemoRecord => {
      const copy = cloneRecord(p);
      const id = Wire.text(copy, 'id');
      copy['active'] = id === this.activeModelProfileId;
      copy['changes'] = this.computeDemoProfileChanges(copy);
      return copy;
    });
    const out = demoRecord(
      ['revision', 'active', 'profiles', 'events'],
      [this.modelProfilesRevision, this.activeModelProfileId, views, cloneRecords(this.modelProfileEvents)]
    );
    if (this.modelProfileRollbacks.length > 0) {
      const top = cloneRecord(this.modelProfileRollbacks[this.modelProfileRollbacks.length - 1]);
      out['rollback'] = top;
      out['rollbacks'] = cloneRecords(this.modelProfileRollbacks.slice().reverse());
    }
    return out;
  }

  private modelProfilesRoute(parts: string[], query: Record<string, string>, method: string, body: DemoRecord): DemoRecord {
    if (parts.length === 1 && method === 'GET') {
      return this.demoModelProfilesCatalog();
    }
    if (parts.length === 2 && parts[1] === 'rollback' && method === 'POST') {
      if (this.modelProfileRollbacks.length === 0) throw new HttpFailure(400, 'no_rollback');
      const undo = this.modelProfileRollbacks.pop()!;
      const prevPurposes = Wire.object(undo, 'purposes_snapshot');
      this.livePurposeBindings = new Map();
      for (const k of Object.keys(prevPurposes)) {
        this.livePurposeBindings.set(k, cloneRecord(Wire.object(prevPurposes, k)));
      }
      const prevLaunchers = Wire.object(undo, 'launchers_snapshot');
      this.liveLauncherModels = new Map();
      for (const k of Object.keys(prevLaunchers)) {
        this.liveLauncherModels.set(k, cloneRecord(Wire.object(prevLaunchers, k)));
      }
      const targetProfile = Wire.text(undo, 'to');
      this.activeModelProfileId = targetProfile;
      this.modelProfilesRevision++;
      this.modelProfileEvents.unshift(demoRecord(
        ['at', 'action', 'to', 'changed'],
        [new Date().toISOString(), 'rollback', targetProfile, Wire.strings(undo, 'changes')]
      ));
      return this.demoModelProfilesCatalog();
    }
    if (parts.length === 2 && parts[1] === 'deactivate' && method === 'POST') {
      const prev = this.activeModelProfileId;
      this.activeModelProfileId = '';
      this.modelProfilesRevision++;
      this.modelProfileEvents.unshift(demoRecord(['at', 'action', 'from'], [new Date().toISOString(), 'deactivate', prev]));
      return this.demoModelProfilesCatalog();
    }
    if (parts.length === 2 && method === 'PUT') {
      const id = parts[1];
      if (!/^[a-z0-9][a-z0-9_-]{0,31}$/.test(id) || id === 'rollback') {
        throw new HttpFailure(400, 'invalid_profile_id');
      }
      if (this.hasForbiddenProfileCredentialKey(body)) {
        throw new HttpFailure(400, 'demo_invalid_input');
      }
      if (Wire.number(body, 'revision', -1) !== this.modelProfilesRevision) {
        throw new HttpFailure(409, 'model_profile_conflict');
      }
      const name = Wire.text(body, 'name').trim();
      if (!name || Array.from(name).length > 40) throw new HttpFailure(400, 'demo_invalid_input');
      const description = Wire.text(body, 'description').trim();
      const idx = this.modelProfilesData.findIndex((p: DemoRecord) => Wire.text(p, 'id') === id);
      if (idx < 0 && this.modelProfilesData.length >= 20) {
        throw new HttpFailure(400, 'too_many_profiles');
      }
      let existing = idx >= 0 ? cloneRecord(this.modelProfilesData[idx]) : demoRecord(
        ['id', 'name', 'purposes', 'launchers', 'tiers'],
        [id, name, demoRecord([], []), demoRecord([], []), demoRecord([], [])]
      );
      existing['name'] = name;
      if (description) existing['description'] = description;
      else existing = omitFields(existing, ['description']);

      if (Wire.bool(body, 'capture')) {
        const capPurposes: DemoRecord = {};
        this.livePurposeBindings.forEach((v: DemoRecord, k: string) => { capPurposes[k] = cloneRecord(v); });
        existing['purposes'] = capPurposes;
        const capLaunchers: DemoRecord = {};
        this.liveLauncherModels.forEach((v: DemoRecord, k: string) => { capLaunchers[k] = cloneRecord(v); });
        existing['launchers'] = capLaunchers;
      } else {
        existing['purposes'] = Wire.has(body, 'purposes') ? cloneRecord(Wire.object(body, 'purposes')) : demoRecord([], []);
        existing['launchers'] = Wire.has(body, 'launchers') ? cloneRecord(Wire.object(body, 'launchers')) : demoRecord([], []);
        existing['tiers'] = Wire.has(body, 'tiers') ? cloneRecord(Wire.object(body, 'tiers')) : demoRecord([], []);
      }
      existing['updated_at'] = new Date().toISOString();
      if (idx >= 0) {
        this.modelProfilesData[idx] = existing;
      } else {
        this.modelProfilesData.push(existing);
      }
      this.modelProfilesRevision++;
      this.modelProfileEvents.unshift(demoRecord(['at', 'action', 'to'], [new Date().toISOString(), 'save', id]));
      return this.demoModelProfilesCatalog();
    }
    if (parts.length === 2 && method === 'DELETE') {
      const id = parts[1];
      if (Wire.has(query as DemoRecord, 'revision')) {
        const rev = Number(query['revision']);
        if (!Number.isFinite(rev) || rev !== this.modelProfilesRevision) {
          throw new HttpFailure(409, 'model_profile_conflict');
        }
      }
      const idx = this.modelProfilesData.findIndex((p: DemoRecord) => Wire.text(p, 'id') === id);
      if (idx < 0) throw new HttpFailure(404, 'model_profile_not_found');
      this.modelProfilesData = this.modelProfilesData.filter((_: DemoRecord, i: number) => i !== idx);
      if (this.activeModelProfileId === id) this.activeModelProfileId = '';
      this.modelProfilesRevision++;
      this.modelProfileEvents.unshift(demoRecord(['at', 'action', 'to'], [new Date().toISOString(), 'delete', id]));
      return this.demoModelProfilesCatalog();
    }
    if (parts.length === 3 && parts[2] === 'apply' && method === 'POST') {
      const id = parts[1];
      const profile = this.modelProfilesData.find((p: DemoRecord) => Wire.text(p, 'id') === id);
      if (!profile) throw new HttpFailure(404, 'model_profile_not_found');
      const changed = this.computeDemoProfileChanges(profile);
      const purposesSnap: DemoRecord = {};
      this.livePurposeBindings.forEach((v: DemoRecord, k: string) => { purposesSnap[k] = cloneRecord(v); });
      const launchersSnap: DemoRecord = {};
      this.liveLauncherModels.forEach((v: DemoRecord, k: string) => { launchersSnap[k] = cloneRecord(v); });

      this.modelProfileRollbacks.push(demoRecord(
        ['id', 'to', 'at', 'changes', 'purposes_snapshot', 'launchers_snapshot'],
        [String(++this.counter), this.activeModelProfileId, new Date().toISOString(), changed, purposesSnap, launchersSnap]
      ));

      const purposes = Wire.object(profile, 'purposes');
      for (const catId of Object.keys(purposes)) {
        this.livePurposeBindings.set(catId, cloneRecord(Wire.object(purposes, catId)));
      }
      const launchers = Wire.object(profile, 'launchers');
      for (const lname of Object.keys(launchers)) {
        const nextFields = cloneRecord(this.liveLauncherModels.get(lname) || {});
        const patch = Wire.object(launchers, lname);
        for (const f of Object.keys(patch)) {
          nextFields[f] = patch[f];
        }
        this.liveLauncherModels.set(lname, nextFields);
      }
      const prev = this.activeModelProfileId;
      this.activeModelProfileId = id;
      this.modelProfilesRevision++;
      this.modelProfileEvents.unshift(demoRecord(
        ['at', 'action', 'from', 'to', 'changed'],
        [new Date().toISOString(), 'switch', prev, id, changed]
      ));
      return this.demoModelProfilesCatalog();
    }
    throw new HttpFailure(404, 'demo_unsupported');
  }

  private sanitizeLauncherView(raw: DemoRecord): DemoRecord {
    return omitFields(cloneRecord(raw), ['api_key', 'api_key_reference', 'headers', 'env', 'machine_keys', 'machine_key_references']);
  }

  private launchersRoute(parts: string[], query: Record<string, string>, method: string, body: DemoRecord): DemoRecord {
    if (parts.length === 1 && method === 'GET') {
      const views = this.launchersData.map((l: DemoRecord) => this.sanitizeLauncherView(l));
      return demoRecord(['launchers', 'sync'], [views, cloneRecords(this.launcherSyncData)]);
    }
    if (parts.length === 2 && parts[1] === 'presets' && method === 'GET') {
      return demoRecord(['presets'], [cloneRecords(this.launcherPresetsData)]);
    }
    if (parts.length === 2 && parts[1] === 'health' && method === 'GET') {
      const records = this.launchersData
        .filter((l: DemoRecord) => Wire.text(l, 'source') === 'persona')
        .map((l: DemoRecord) => demoRecord(
          ['launcher', 'machine', 'state', 'checked_at'],
          [Wire.text(l, 'name'), DEMO_MACHINE, 'healthy', '2026-12-03T09:00:00Z']
        ));
      return demoRecord(['records'], [records]);
    }
    if (parts.length === 3 && parts[1] === 'health' && parts[2] === 'check' && method === 'POST') {
      const records = this.launchersData
        .filter((l: DemoRecord) => Wire.text(l, 'source') === 'persona')
        .map((l: DemoRecord) => demoRecord(
          ['launcher', 'machine', 'state', 'checked_at'],
          [Wire.text(l, 'name'), query['machine'] || DEMO_MACHINE, 'healthy', new Date().toISOString()]
        ));
      return demoRecord(['records'], [records]);
    }
    if (parts.length === 2 && parts[1] === 'test' && method === 'POST') {
      const apiKey = Wire.text(body, 'api_key').toLowerCase();
      const model = Wire.text(body, 'model', 'glm-5');
      if (apiKey.includes('region') || apiKey.includes('blocked')) {
        return demoRecord(['ok', 'ms', 'code', 'error'], [false, 95, 'region_blocked', 'This provider is not available in your region.']);
      }
      if (apiKey.includes('bad')) {
        return demoRecord(['ok', 'ms', 'error'], [false, 120, 'Invalid API key (401)']);
      }
      return demoRecord(['ok', 'ms', 'model'], [true, 280, model]);
    }
    if (parts.length === 2 && parts[1] === 'discover' && method === 'POST') {
      const models: DemoRecord[] = [
        demoRecord(['id', 'name', 'context_window', 'efforts', 'default_effort'], ['glm-5', 'GLM-5', 200000, ['low', 'medium', 'high'], 'high']),
        demoRecord(['id', 'name', 'context_window'], ['glm-4.5-air', 'GLM-4.5 Air', 128000]),
        demoRecord(['id', 'name', 'context_window'], ['claude-sonnet-4-5', 'Claude Sonnet 4.5', 200000])
      ];
      return demoRecord(['models'], [models]);
    }
    if (parts.length === 2 && parts[1] === 'import') {
      if (method === 'GET') {
        const machine = query['machine'] || DEMO_MACHINE;
        const providers: DemoRecord[] = [
          demoRecord(
            ['name', 'base_url', 'auth', 'has_key', 'model', 'aliases', 'models'],
            ['cc_imported', 'https://relay.example.test', 'api_key', true, 'claude-sonnet-4-5', ['cc_imp'], [demoRecord(['id', 'name'], ['claude-sonnet-4-5', 'Claude Sonnet 4.5'])]]
          )
        ];
        return demoRecord(['machine', 'providers'], [machine, providers]);
      }
      if (method === 'POST') {
        const providers = Wire.strings(body, 'providers');
        const created: string[] = [];
        const updated: string[] = [];
        for (const pname of providers) {
          const exists = this.launchersData.some((l: DemoRecord) => Wire.text(l, 'name') === pname);
          if (exists) {
            updated.push(pname);
          } else {
            this.launchersData.push(demoRecord(
              ['name', 'display_name', 'source', 'kind', 'api', 'agent', 'base_url', 'model', 'auth', 'has_key', 'machines', 'origin'],
              [pname, pname, 'persona', 'launcher', 'messages', 'claude', 'https://relay.example.test', 'claude-sonnet-4-5', 'api_key', true, [DEMO_MACHINE], 'zshrc:' + pname + '@' + DEMO_MACHINE]
            ));
            created.push(pname);
          }
        }
        return demoRecord(['created', 'updated'], [created, updated]);
      }
    }
    if (parts.length === 1 && method === 'POST') {
      const presetId = Wire.text(body, 'preset');
      const preset = presetId ? this.launcherPresetsData.find((p: DemoRecord) => Wire.text(p, 'id') === presetId) : undefined;
      let name = Wire.text(body, 'name').trim();
      if (!name && preset) {
        const base = presetId.split('/').pop() || 'provider';
        let candidate = base;
        let n = 2;
        while (this.launchersData.some((l: DemoRecord) => Wire.text(l, 'name') === candidate)) {
          candidate = base + '_' + (n++);
        }
        name = candidate;
      }
      if (!name || !/^[A-Za-z_][A-Za-z0-9_-]*$/.test(name) || ['claude', 'presets', 'test', 'discover', 'import'].includes(name)) {
        throw new HttpFailure(400, 'invalid_launcher_name');
      }
      if (this.launchersData.some((l: DemoRecord) => Wire.text(l, 'name') === name)) {
        throw new HttpFailure(409, 'launcher_exists');
      }
      const displayName = Wire.text(body, 'display_name').trim() || (preset ? Wire.text(preset, 'display_name', Wire.text(preset, 'name')) : name);
      const baseUrl = Wire.text(body, 'base_url').trim() || (preset ? Wire.text(preset, 'base_url') : '');
      const model = Wire.text(body, 'model').trim() || (preset ? Wire.text(preset, 'model') : '');
      const kind = Wire.text(body, 'kind', preset ? Wire.text(preset, 'kind', 'launcher') : 'launcher');
      const auth = Wire.text(body, 'auth', preset ? Wire.text(preset, 'auth', 'api_key') : 'api_key');
      const hasKey = !!Wire.text(body, 'api_key').trim() || !!Wire.text(body, 'api_key_reference').trim();
      const hasHeaders = !!Wire.text(body, 'headers').trim();
      const hasEnv = !!Wire.text(body, 'env').trim();

      const created = demoRecord(
        ['name', 'display_name', 'source', 'kind', 'api', 'agent', 'base_url', 'model', 'auth', 'has_key', 'has_headers', 'has_env', 'share', 'delivery', 'own_service', 'machines'],
        [
          name, displayName, 'persona', kind, Wire.text(body, 'api', 'messages'), Wire.text(body, 'agent', 'claude'),
          baseUrl, model, auth, hasKey, hasHeaders, hasEnv,
          Wire.text(body, 'share', 'all'), Wire.text(body, 'delivery', 'on_demand'), Wire.text(body, 'own_service', 'skip'),
          [DEMO_MACHINE]
        ]
      );
      if (Array.isArray(body['models'])) created['models'] = body['models'];
      if (Wire.text(body, 'proxy')) created['proxy'] = Wire.text(body, 'proxy');
      if (Wire.text(body, 'no_proxy')) created['no_proxy'] = Wire.text(body, 'no_proxy');
      if (presetId) created['origin'] = 'preset:' + presetId;
      this.launchersData.push(created);

      const view = this.sanitizeLauncherView(created);
      const out = demoRecord(['launcher'], [view]);
      if (Array.isArray(body['assign'])) {
        const reqAssign = Wire.strings(body, 'assign');
        const assigned: string[] = [];
        for (const pId of reqAssign) {
          if (['assistant', 'agent.new'].includes(pId)) {
            this.livePurposeBindings.set(pId, demoRecord(['provider', 'model'], ['launcher.' + name, model]));
            assigned.push(pId);
          }
        }
        out['assigned'] = assigned;
        out['kept'] = [];
      }
      return out;
    }
    if (parts.length >= 2) {
      const name = parts[1];
      const idx = this.launchersData.findIndex((l: DemoRecord) => Wire.text(l, 'name') === name);
      if (idx < 0) throw new HttpFailure(404, 'launcher_not_found');
      const target = this.launchersData[idx];

      if (parts.length === 2 && method === 'GET') {
        return demoRecord(['launcher'], [this.sanitizeLauncherView(target)]);
      }
      if (parts.length === 2 && method === 'PUT') {
        if (Wire.text(target, 'source') !== 'persona') throw new HttpFailure(404, 'err_not_managed');
        const updated = cloneRecord(target);
        const copyFields = ['display_name', 'kind', 'api', 'agent', 'base_url', 'model', 'small_model', 'subagent_model',
          'opus_model', 'sonnet_model', 'haiku_model', 'fable_model', 'auth', 'proxy', 'no_proxy', 'effort',
          'share', 'delivery', 'own_service', 'via_machine'];
        for (const f of copyFields) {
          if (Wire.has(body, f)) updated[f] = body[f];
        }
        for (const nf of ['timeout_ms', 'compact_window', 'max_context']) {
          if (Wire.has(body, nf)) updated[nf] = body[nf];
        }
        if (Wire.has(body, 'subagent_force')) updated['subagent_force'] = body['subagent_force'];
        if (Wire.has(body, 'models')) updated['models'] = body['models'];
        if (Wire.has(body, 'scope_machines')) updated['scope_machines'] = body['scope_machines'];
        if (Wire.text(body, 'api_key').trim() || Wire.text(body, 'api_key_reference').trim()) {
          updated['has_key'] = true;
        }
        if (Wire.has(body, 'headers')) updated['has_headers'] = !!Wire.text(body, 'headers').trim();
        if (Wire.has(body, 'env')) updated['has_env'] = !!Wire.text(body, 'env').trim();
        this.launchersData[idx] = updated;
        return demoRecord(['launcher'], [this.sanitizeLauncherView(updated)]);
      }
      if (parts.length === 2 && method === 'DELETE') {
        if (Wire.text(target, 'source') === 'persona') {
          this.launchersData = this.launchersData.filter((_: DemoRecord, i: number) => i !== idx);
          return demoRecord(['ok', 'deleted'], [true, true]);
        }
        const hiddenCopy = cloneRecord(target);
        hiddenCopy['hidden'] = true;
        this.launchersData[idx] = hiddenCopy;
        return demoRecord(['ok', 'hidden'], [true, true]);
      }
      if (parts.length === 3 && parts[2] === 'restore' && method === 'POST') {
        const restored = cloneRecord(target);
        restored['hidden'] = false;
        this.launchersData[idx] = restored;
        return demoRecord(['ok'], [true]);
      }
      if (parts.length === 3 && parts[2] === 'check' && method === 'POST') {
        const model = Wire.text(target, 'model', 'claude-sonnet-4-5');
        return demoRecord(['check'], [demoRecord(['ok', 'agent', 'model', 'answer', 'millis'], [true, Wire.text(target, 'agent', 'claude'), model, 'OK', 340])]);
      }
      if (parts.length === 3 && parts[2] === 'quota' && method === 'GET') {
        const title = Wire.text(target, 'display_name', name);
        const quota = demoRecord(
          ['gateway', 'gateway_name', 'key_name', 'budget', 'pools', 'usage'],
          [
            name,
            title,
            'demo-key',
            [demoRecord(['label', 'used', 'limit', 'unit', 'used_ratio'], ['Monthly Budget', 24.5, 100, 'usd', 0.245])],
            [demoRecord(['name', 'state', 'detail', 'windows'], ['Primary Pool', 'available', 'Healthy', [demoRecord(['label', 'used_ratio'], ['5h Window', 0.18])]])],
            [demoRecord(['label', 'period', 'requests', 'tokens', 'cost_usd'], ['Today', 'day', 42, 128500, 0.85])]
          ]
        );
        return demoRecord(['machine', 'checked_at', 'quota'], [DEMO_MACHINE, new Date().toISOString(), quota]);
      }
    }
    throw new HttpFailure(404, 'demo_unsupported');
  }
}
