// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The fixture format, its loader and the replay, held to their own contract
// (desktop-console plan Task 1.4).
//
// Three things are under test here, and each names the mutation it catches:
//
//   - **the loader verifies before it replays.** A fixture whose redaction
//     marker names an unknown redactor, whose digest does not match its body,
//     whose record count disagrees with its header, whose records are stamped
//     backwards, or whose records carry an address is refused by name -- so a
//     file edited after it was written cannot reach a screen.
//   - **the replay is the recording.** The recorded gaps are the replayed gaps
//     (160 s stays 160 s), the documents go through `FeedTracker`, and the
//     notices arrive where they arrived. A replay that fired its records
//     back-to-back passes nothing here, which is the point: the eight cases the
//     design asks the owner to record are *about* time.
//   - **the committed fixture is the code path's output.** The synthetic
//     fixture in `test/fixtures/` is regenerated from `test/unit/synthetic.ts`
//     and compared byte for byte, so a hand-edited fixture -- even one whose
//     digest was recomputed -- fails, and the file cannot drift from the
//     documents it claims to be made of.
//   - **the e2e stub answers the two argvs the managed screens' reads are, and
//     refuses every other one.** `test/fixtures/bin/fugaro` is a fixture of this
//     directory (`test/fixtures/bin`, which the directory test below names), and
//     the managed-project screens' plan's CM12 puts its two new arms -- the
//     `managed status --json` and `project policy show --json` documents the
//     Project tab's later sections are drawn from -- under test here: the
//     property that makes the console's hermetic suite a fence rather than a
//     stub is that a read nobody asked for is refused by name, and the mutation
//     that proves it (an arm answering an argv it was not given) lands in this
//     file. `test/unit/cli-stub.test.ts` holds the same stub's older arms.
//
// The fake clock below is the whole reason this file can be fast: `Timers` is an
// argument (`src/main/spawn.ts`), so a replay's schedule is observed instead of
// waited for, and the *recorded* delays are asserted directly.

import { copyFileSync, mkdtempSync, readdirSync, readFileSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { spawnSync } from 'node:child_process'

import { describe, expect, it } from 'vitest'

import { FeedTracker } from '../../src/main/spawn'
import type { Notice, Timers } from '../../src/main/spawn'
import { MAX_LIVE_FEEDS } from '../../src/source/cli'
import {
  FIXTURE_CASES,
  FIXTURE_DIRECTORY,
  FIXTURE_FORMAT_VERSION,
  FIXTURE_HEADER_KEY,
  FixtureRefusal,
  FixtureSource,
  MAX_REPLAY_FEEDS,
  SYNTHETIC_NOTE,
  loadFixture,
  writeFixture,
} from '../../src/source/fixture'
import type { FixtureRecord, LoadedFixture } from '../../src/source/fixture'
import { REDACTOR_VERSION } from '../../src/source/redact'
import type { Snapshot } from '../../src/source/source'
import { SYNTHETIC_LITERALS, SYNTHETIC_META, SYNTHETIC_SOURCE, SYNTHETIC_WHERE, syntheticFixture } from './synthetic'

/** theSource is the committed fixture's text, read from disk. */
function theSource(): string {
  return readFileSync(SYNTHETIC_WHERE, 'utf8')
}

/** loaded is the committed fixture, verified. */
function loaded(): LoadedFixture {
  return loadFixture(theSource(), SYNTHETIC_WHERE)
}

/**
 * FakeTimers is a `Timers` a test drives: it records what was scheduled and
 * when, and `advanceTo` runs everything due, in order. It is what lets the tests
 * below assert a *recorded* delay rather than wait for it.
 */
class FakeTimers implements Timers {
  #now = 0
  #next = 1
  readonly #due: { id: number; at: number; handler: () => void }[] = []

  get scheduled(): readonly number[] {
    return this.#due.map((timer) => timer.at)
  }

  setTimeout(handler: () => void, ms: number): ReturnType<typeof setTimeout> {
    const id = this.#next
    this.#next += 1
    this.#due.push({ id, at: this.#now + ms, handler })
    return id as unknown as ReturnType<typeof setTimeout>
  }

  clearTimeout(handle: ReturnType<typeof setTimeout>): void {
    const id = handle as unknown as number
    const index = this.#due.findIndex((timer) => timer.id === id)
    if (index >= 0) this.#due.splice(index, 1)
  }

  /** advanceTo runs every timer due at or before `at`, earliest first. */
  advanceTo(at: number): void {
    for (;;) {
      const index = this.#due.findIndex((timer) => timer.at <= at)
      if (index < 0) break
      const [timer] = this.#due.splice(index, 1)
      if (timer === undefined) break
      this.#now = timer.at
      timer.handler()
    }
    this.#now = Math.max(this.#now, at)
  }
}

/** sourceOver builds a `FixtureSource` over a text a test wrote. */
function sourceOver(text: string, timers: Timers, where = 'a test fixture'): FixtureSource {
  return new FixtureSource({ fixture: loadFixture(text, where), timers })
}

/** collected is the notices and snapshots a feed delivered, plus its end. */
interface Collected {
  readonly snapshots: Snapshot[]
  readonly notices: Notice[]
  readonly ended: { reason: string; sentence: string | null; snapshots: number }[]
}

function collect(feed: ReturnType<FixtureSource['subscribeLive']>): Collected {
  const snapshots: Snapshot[] = []
  const notices: Notice[] = []
  const ended: Collected['ended'] = []
  feed.onChange((snapshot) => snapshots.push(snapshot))
  feed.onNotice((notice) => notices.push(notice))
  feed.onEnded((end) => ended.push({ reason: end.reason, sentence: end.sentence, snapshots: end.snapshots }))
  return { snapshots, notices, ended }
}

describe('the fixture format and its loader', () => {
  it('refuses a file that is not a fixture at all', () => {
    for (const text of [
      '',
      'not json\n',
      '[]\n',
      '{"runs":[]}\n',
      '{"fugaro_fixture":{}}\n',
    ]) {
      expect(() => loadFixture(text, 'x.ndjson')).toThrow(FixtureRefusal)
    }
  })

  it('refuses a fixture whose redaction marker this build does not know', () => {
    const text = theSource()
    const withoutMarker = text.replace(JSON.stringify(REDACTOR_VERSION), '"fugaro-console-redact/0"')
    expect(() => loadFixture(withoutMarker)).toThrow(/does not know|redacted by/)
    // And a header that names no redactor at all is refused too: a fixture is
    // only as safe as the rules that made it, and a header must name them.
    const header = JSON.parse(text.slice(0, text.indexOf('\n'))) as Record<string, unknown>
    const inner = header[FIXTURE_HEADER_KEY] as Record<string, unknown>
    delete inner['redactor']
    const rebuilt = `${JSON.stringify(header)}\n${text.slice(text.indexOf('\n') + 1)}`
    expect(() => loadFixture(rebuilt)).toThrow(/names no redactor/)
  })

  it('refuses a fixture whose hash does not verify', () => {
    const text = theSource()
    const body = text.slice(text.indexOf('\n') + 1)
    // A body edited after the fact: the digest no longer describes it.
    const edited = text.replace(body, body.replace('"observe"', '"enforce"'))
    expect(edited).not.toBe(text)
    expect(() => loadFixture(edited)).toThrow(/does not verify/)
    // A header whose digest was recomputed by hand still has to survive the
    // audit and the count: this one claims a record that is not there.
    const lines = text.trimEnd().split('\n')
    const head = JSON.parse(lines[0] ?? '') as Record<string, unknown>
    const fields = head[FIXTURE_HEADER_KEY] as Record<string, unknown>
    fields['records'] = 999
    expect(() => loadFixture(`${JSON.stringify(head)}\n${lines.slice(1).join('\n')}\n`)).toThrow(
      /records; its header says/,
    )
  })

  it('refuses a fixture whose records are in the wrong order, or malformed', () => {
    const records: FixtureRecord[] = [
      { at: '2026-10-15T12:00:05Z', document: { day: '2026-10-15' } },
      { at: '2026-10-15T12:00:00Z', document: { day: '2026-10-15' } },
    ]
    const text = writeFixture(records, SYNTHETIC_META)
    expect(() => loadFixture(text)).toThrow(/before record 1/)
    // A record with neither shape, and one with both: the writer is handed a
    // deliberately broken record here, which is the only way to build one.
    const neither = writeFixture([{ at: '2026-10-15T12:00:00Z' } as unknown as FixtureRecord], SYNTHETIC_META)
    expect(() => loadFixture(neither)).toThrow(/exactly one of/)
    const both = writeFixture(
      [{ at: '2026-10-15T12:00:00Z', document: { a: 1 }, notice: 'x' } as unknown as FixtureRecord],
      SYNTHETIC_META,
    )
    expect(() => loadFixture(both)).toThrow(/exactly one of/)
    const noStamp = writeFixture([{ document: { a: 1 } } as unknown as FixtureRecord], SYNTHETIC_META)
    expect(() => loadFixture(noStamp)).toThrow(/arrival stamp/)
  })

  it('refuses a fixture whose records carry what the redactor removes', () => {
    // The digest can be right and the contents still wrong: this is the audit
    // doing work a hash cannot, and it is why a fixture is verified twice.
    const text = writeFixture(
      [
        { at: '2026-10-15T12:00:00Z', document: { runs: [{ title: 'ask ana@example.com' }] } },
        { at: '2026-10-15T12:00:01Z', notice: 'reading /Users/ana/src/fugaro' },
        { at: '2026-10-15T12:00:02Z', document: { project: 'fugaro' } },
      ],
      SYNTHETIC_META,
    )
    expect(() => loadFixture(text, 'planted.ndjson')).toThrow(/still holds an address/)
    const notice = writeFixture([{ at: '2026-10-15T12:00:00Z', notice: 'at /Users/ana' }], SYNTHETIC_META)
    expect(() => loadFixture(notice)).toThrow(/record 1 still holds a filesystem path/)
    const project = writeFixture(
      [{ at: '2026-10-15T12:00:00Z', document: { project: 'fugaro' } }],
      SYNTHETIC_META,
    )
    expect(() => loadFixture(project)).toThrow(/not this class's marker/)
  })

  it('refuses a header that carries what the redactor removes', () => {
    // **The digest covers the body, not the header**, so a header edited after
    // the recorder wrote it passes every check above this one -- and it is the
    // half a reader sees: `FixtureSource` hands a screen the header's `project`
    // as the installation's name. A header carrying identity means the file was
    // edited by hand, which is exactly what the audit is here to catch.
    const records: FixtureRecord[] = [{ at: '2026-10-15T12:00:00Z', document: { day: '2026-10-15' } }]
    const addressed = writeFixture(records, { ...SYNTHETIC_META, project: 'ana@example.com' })
    expect(() => loadFixture(addressed, 'edited.ndjson')).toThrow(
      /edited\.ndjson's header at project still holds an address/,
    )
    const pathy = writeFixture(records, { ...SYNTHETIC_META, note: 'a first look at /Users/ana/src/fugaro' })
    expect(() => loadFixture(pathy)).toThrow(/header at note still holds a filesystem path/)
    // A key in the header is audited too, on the same rules as a document's.
    // `writeFixture` writes only the fields it knows, so this one is hand-made:
    // which is the whole threat, a file edited after the recorder wrote it.
    const keyed = writeFixture(records, SYNTHETIC_META).replace('"synthetic":', '"acme/secret-repo":1,"synthetic":')
    expect(() => loadFixture(keyed)).toThrow(/is a key that carries a repository path/)
    // And the header this repository commits, written by the same redaction
    // path, is clean -- otherwise the fixture above would be a refusal.
    expect(() => { loadFixture(theSource(), SYNTHETIC_WHERE) }).not.toThrow()
  })

  it('verifies the committed synthetic fixture, and says it is synthetic', () => {
    const fixture = loaded()
    expect(fixture.header.version).toBe(FIXTURE_FORMAT_VERSION)
    expect(fixture.header.redactor).toBe(REDACTOR_VERSION)
    expect(fixture.header.synthetic).toBe(true)
    expect(fixture.header.note).toBe(SYNTHETIC_NOTE)
    expect(fixture.header.case).toBe('synthetic')
    expect(fixture.header.recorded).toBeUndefined()
    expect(fixture.records).toHaveLength(SYNTHETIC_SOURCE.length)
    // The eight recordings the design asks for are names here, and the README
    // says which are still owner-run. None of them is this file's case.
    expect(FIXTURE_CASES).toHaveLength(8)
    expect(FIXTURE_CASES).not.toContain('synthetic')
    // ...nor Task 3.1's degraded fixture, which is written here for the same
    // reason: a list that mixed the written fixtures with the recordings would
    // leave a reader working out which name was real.
    expect(FIXTURE_CASES).not.toContain('degraded')
  })

  it('quotes the digest the committed fixture actually carries (README drift)', () => {
    // The review of Task 3.2 found the README quoting `2c8a636f…` while the
    // committed header said `24cdc5f8…`: the fixture was rewritten by a later
    // task and the sentence quoting it was not. A reader who "fixed" the fixture
    // to match the README would break this file's byte-identity test, so the two
    // are held together here -- the README's own hex, against the header's.
    const readme = readFileSync(join(__dirname, '..', '..', 'README.md'), 'utf8')
    const quoted = /"sha256":"([0-9a-f]{64})"/.exec(readme)?.[1]
    expect(quoted).toBe(loaded().header.sha256)
    expect(readme).toContain(`"case":"${loaded().header.case}"`)
  })

  it('is exactly what the redaction path writes from the documents in source', () => {
    // Regenerated rather than trusted: a fixture edited by hand -- even one whose
    // sha256 was recomputed -- differs from this, and a fixture that stopped
    // matching the documents it claims to be made of is a fixture nobody can
    // reason about.
    expect(theSource()).toBe(syntheticFixture())
    expect(syntheticFixture()).toContain('<project>')
  })

  it('keeps the replay ceiling the live source uses', () => {
    expect(MAX_REPLAY_FEEDS).toBe(MAX_LIVE_FEEDS)
  })
})

describe('the replaying source', () => {
  it('replays the recording on the recording\'s own clock', () => {
    const timers = new FakeTimers()
    const source = sourceOver(theSource(), timers)
    const feed = source.subscribeLive({})
    collect(feed)
    // The recording's own offsets: 0 s, 5 s, 8 s, 100 s, 260 s, 261 s.
    expect(timers.scheduled).toEqual([0, 5_000, 8_000, 100_000, 260_000, 261_000])
  })

  it('delivers the same frames a live child would, gap and notices included', async () => {
    const timers = new FakeTimers()
    const source = sourceOver(theSource(), timers)
    const feed = source.subscribeLive({})
    const seen = collect(feed)

    expect(feed.latest).toBeNull()
    const first = feed.current()
    timers.advanceTo(0)
    const snapshot = await first
    expect(snapshot.sequence).toBe(1)
    expect(snapshot.receivedAt).toBe('2026-10-15T12:00:00Z')
    expect(snapshot.day).toBe('2026-10-15')
    expect(snapshot.rolled).toBe(false)

    // The degraded mode's sentence arrives between two documents, and travels
    // with the *next* snapshot -- which is what a screen's header warning needs.
    timers.advanceTo(8_000)
    expect(seen.notices.map((notice) => notice.text)).toEqual(['no budget backend: showing run records only'])
    expect(seen.snapshots).toHaveLength(2)

    // The recorded gap stays a gap: at 100 s no third document has arrived...
    timers.advanceTo(100_000)
    expect(seen.snapshots).toHaveLength(3)
    expect(seen.snapshots[2]?.notices).toHaveLength(1)
    // ...and the 160 s of nothing after it is 160 s of nothing.
    timers.advanceTo(259_000)
    expect(seen.snapshots).toHaveLength(3)
    timers.advanceTo(261_000)
    expect(seen.snapshots).toHaveLength(5)
    expect(seen.snapshots[4]?.document).toMatchObject({
      connection: { state: 'live' },
      repos: [{ percent: 100 }],
    })
    // The feed ends where the recording ends, and says how much it delivered.
    expect(seen.ended).toEqual([{ reason: 'stopped', sentence: null, snapshots: 5 }])
    expect(feed.latest?.sequence).toBe(5)
  })

  it('agrees with FeedTracker, which is what a real feed goes through', () => {
    const fixture = loaded()
    const tracker = new FeedTracker()
    const expected = fixture.records.flatMap((record) =>
      'document' in record ? [tracker.push(record.document, record.at)] : [],
    )
    const timers = new FakeTimers()
    const seen = collect(sourceOver(theSource(), timers).subscribeLive({}))
    timers.advanceTo(Number.MAX_SAFE_INTEGER)
    expect(seen.snapshots.map((snapshot) => [snapshot.sequence, snapshot.receivedAt, snapshot.day, snapshot.rolled])).toEqual(
      expected.map((frame) => [frame.sequence, frame.receivedAt, frame.day, frame.rolled]),
    )
    expect(seen.snapshots).toHaveLength(5)
  })

  it('answers a second subscription with the feed it has, and no second replay', () => {
    const timers = new FakeTimers()
    const source = sourceOver(theSource(), timers)
    const first = source.subscribeLive({})
    const scheduledOnce = timers.scheduled.length
    expect(source.subscribeLive({})).toBe(first)
    expect(timers.scheduled).toHaveLength(scheduledOnce)
    // A different argument set is a different subscription, as in `cli.ts`.
    expect(source.subscribeLive({ repo: 'r-1a2b3c4d/r-5e6f7a8b' })).not.toBe(first)
    // A feed that has ended is not live: the next call replays from the start.
    timers.advanceTo(Number.MAX_SAFE_INTEGER)
    expect(source.subscribeLive({})).not.toBe(first)
  })

  it('finds the graph replay through the stop a hidden tab sends, which names `visible`', async () => {
    // The Graph tab's two calls differ by one argument: the poll names the
    // scope, the stop adds `visible: false`, and that argument reaches no word
    // of the child's argv -- so it is no part of the replay's identity either
    // (`argsKey`, over `keyedArguments` in `src/main/spawn.ts`). Keyed on the
    // whole object, the stop would find no replay, answer nothing, and leave a
    // recording playing for a tab nobody is looking at.
    const timers = new FakeTimers()
    const source = sourceOver(theSource(), timers)
    const feed = source.subscribeGraph({ source: 'all' })
    const seen = collect(feed)
    expect(source.subscribeGraph({ source: 'all', visible: true })).toBe(feed)
    await source.stopGraphWatch({ source: 'all', visible: false })
    expect(seen.ended).toEqual([{ reason: 'stopped', sentence: null, snapshots: 0 }])
    // Nothing of the recording arrives after the stop, and the replay is
    // forgotten: the tab coming back starts a fresh one.
    timers.advanceTo(Number.MAX_SAFE_INTEGER)
    expect(seen.snapshots).toHaveLength(0)
    expect(source.subscribeGraph({ source: 'all' })).not.toBe(feed)
  })

  it('stops a replay in the middle, and answers current() honestly', async () => {
    const timers = new FakeTimers()
    const source = sourceOver(theSource(), timers)
    const feed = source.subscribeLive({})
    const seen = collect(feed)
    await feed.stop()
    expect(seen.ended).toEqual([{ reason: 'stopped', sentence: null, snapshots: 0 }])
    expect(seen.snapshots).toHaveLength(0)
    await expect(feed.current()).rejects.toThrow('the recording ended before its first document')
    // A stopped feed delivers nothing more, even if its timers were left behind.
    timers.advanceTo(Number.MAX_SAFE_INTEGER)
    expect(seen.snapshots).toHaveLength(0)
  })

  it('refuses a one-shot read the recording does not hold, and answers the ones it does', async () => {
    const fixture = loaded()
    const source = new FixtureSource({
      fixture,
      documents: { 'budget.show': { day: '2026-10-15', mode: 'observe' } },
      texts: { 'cli.version': 'fugaro 0.6.0-fixture' },
    })
    const budget = await source.showBudget({})
    expect(budget.document['mode']).toBe('observe')
    expect(budget.sequence).toBe(1)
    expect(budget.receivedAt).toBe('2026-10-15T12:04:21Z')
    // A missing read is refused by name rather than answered with the live
    // feed's last document, which would be another command's answer.
    await expect(source.listRuns({})).rejects.toThrow(/holds no runs.list document/)
    await expect(source.runLogLink({ run: '2026-10-15-aa01' })).rejects.toThrow(/holds no run.logLink text/)
    expect((await source.version()).text).toBe('fugaro 0.6.0-fixture')
    // The installation a fixture draws names the recording, not a machine: the
    // header's own project, and no path anywhere.
    expect(source.installation.project).toBe('<project>')
    expect(source.installation.binaryPath).toBe('(fixture)')
    expect(JSON.stringify(source.installation)).not.toContain('/Users/')
  })

  it('closes every feed it started', async () => {
    const timers = new FakeTimers()
    const source = sourceOver(theSource(), timers)
    const feed = source.subscribeLive({})
    const seen = collect(feed)
    await source.close()
    expect(seen.ended).toHaveLength(1)
  })
})

describe('the writer serialises with a stack, and says the same bytes', () => {
  /** written is one record as a fixture line, without the header: what the
   * writer produced for a document, which is where a serialiser bug would show
   * up as a changed file rather than as an error. */
  function written(value: unknown): string {
    // The cast is the test's point: `FixtureRecord` says a document is an
    // object, and these cases deliberately are not, because the serialiser is
    // what decides what a non-object becomes.
    const document = value as Readonly<Record<string, unknown>>
    const line = writeFixture([{ at: '2026-10-15T12:00:00Z', document }], SYNTHETIC_META)
    const newline = line.indexOf('\n')
    return line.slice(newline + 1).trimEnd()
  }

  it('produces byte for byte what `JSON.stringify` produces', () => {
    // The writer's own contract: it is `JSON.stringify` with an explicit stack
    // and nothing else. The cases below are the ones a hand-written serialiser
    // gets wrong -- an empty container, a value that drops out of an object, a
    // value that becomes `null` in an array, a non-finite number, a string that
    // needs escaping, and `toJSON`.
    const cases: readonly unknown[] = [
      null,
      true,
      0,
      -0,
      1.5,
      'plain',
      'quote " backslash \ newline \n tab \t',
      [],
      {},
      [1, 'a', true, null],
      { a: 1, b: 'two', c: false, d: null },
      { nested: { deeper: [{ x: [] }, {}] } },
      { gone: undefined, kept: 1 },
      [undefined, 1],
      { big: 1e21, small: 1e-7, neg: -12.5 },
      { stamped: new Date('2026-10-15T12:00:00Z') },
      { nestedJson: { toJSON: () => ({ a: 1, b: [2] }) } },
      { emptyJson: { toJSON: () => undefined }, after: 1 },
      { deep: { a: { b: { c: { d: [1, [2, [3]]] } } } } },
    ]
    for (const value of cases) {
      expect(written(value), JSON.stringify(value) ?? 'undefined').toBe(
        JSON.stringify({ at: '2026-10-15T12:00:00Z', document: value }),
      )
    }
  })

  it('serialises a document nested ten thousand deep instead of crashing', () => {
    // The hostiles-are-refusals-not-crashes rule, at the writer: V8's recursive
    // serialiser throws `RangeError: Maximum call stack size exceeded` around
    // four thousand levels, and a writer that dies there turns a document the
    // redactor and the loader both refuse into a lost process. The line is
    // written, and the *loader* is what refuses it -- by name.
    const depth = 10_000
    const deep = JSON.parse(`{"a":${'['.repeat(depth)}${']'.repeat(depth)}}`) as Readonly<Record<string, unknown>>
    const text = writeFixture([{ at: '2026-10-15T12:00:00Z', document: deep }], SYNTHETIC_META)
    expect(() => loadFixture(text, 'deep.ndjson')).toThrow(FixtureRefusal)
    // And the same document at an ordinary depth writes and loads as usual.
    const shallow = JSON.parse(`{"a":${'['.repeat(100)}${']'.repeat(100)}}`) as Readonly<Record<string, unknown>>
    const shallowText = writeFixture([{ at: '2026-10-15T12:00:00Z', document: shallow }], SYNTHETIC_META)
    expect(loadFixture(shallowText, 'shallow.ndjson').records).toHaveLength(1)
  })
})

describe('the committed synthetic fixture', () => {
  it("is redaction-clean, so the loader's audit is not doing the heavy lifting", () => {
    const text = theSource()
    expect(text).not.toContain('fixture-sandbox')
    expect(text).not.toContain('fixture-owner')
    expect(text).not.toContain('example.invalid/pull')
    expect(text).toContain('<project>')
    expect(text).toContain('<branch>')
    expect(text).toContain('[redacted-url]')
    expect(text).toContain(SYNTHETIC_NOTE)
  })

  it('loads every file in test/fixtures/, and refuses one that does not verify', () => {
    // **This is the directory the plan's eight OWNER-RUN recordings land in, and
    // the test above it checks only *names*.** A recording committed with a
    // planted address, a stale digest or a wrong record count would then replay
    // into a screen with a green suite -- the suite would be asserting the shape
    // of a directory rather than the contents of the files the owner adds.
    // So every fixture here goes through the loader a screen uses, which
    // verifies the redactor marker, the digest, the count, the record order and
    // the redaction audit, and refuses by name when any of them is wrong.
    const files = readdirSync(FIXTURE_DIRECTORY).filter((name) => name.endsWith('.ndjson'))
    expect(files).toContain('synthetic.ndjson')
    for (const name of files) {
      const path = join(FIXTURE_DIRECTORY, name)
      const text = readFileSync(path, 'utf8')
      // The throw carries the path and the reason (the loader's `where`), so a
      // failure here reads as which file and which check.
      expect(() => loadFixture(text, path)).not.toThrow()
    }
  })

  it('holds exactly the synthetic fixture plus, at most, one file per recorded case', () => {
    // The design's eight recordings are owner-run and do not exist yet, so this
    // directory holds the synthetic one and nothing else *today*. But the
    // owner's recordings land here next -- one file per case, named for the
    // case (`normal.ndjson`, `silent-then-lost.ndjson`, ...) -- so this test
    // must not be the thing that refuses them: an agent-written test that fails
    // on the owner's own follow-up work is a test that would have to be edited
    // before the plan's recordings could be committed. What it asserts instead
    // is what may be here at all: every file is either the synthetic fixture or
    // a case `FIXTURE_CASES` names. A stray file -- a hand-made copy, a
    // recording under a name no case holds -- fails it by name.
    // `degraded.ndjson` is the second agent-written fixture, and it is not one
    // of the eight cases above: the design's eight are *recordings of a live
    // installation*, and the degraded mode is a project with no budget backend
    // at all -- a state the sandbox every recording is made against cannot be
    // put into without changing what the installation is. Task 3.1 writes it
    // from invented documents instead (`console/src/renderer/screens/degraded.ts`
    // draws what the CLI's degraded shape carries, and `degraded.spec.ts` reads
    // this file), so it is named here rather than added to `FIXTURE_CASES`,
    // which is the list of the *recorder's* cases.
    // `bin` is not a case and not a recording: it is the directory holding the
    // stub `fugaro` the e2e specs install (`test/fixtures/bin/fugaro`, Task 3.3),
    // which lives under `test/fixtures/` because that is the directory of things
    // the specs read from disk. It is a directory, so the `.ndjson` sweep above
    // never looks inside it, and the stub itself is asserted where it is used
    // (`test/e2e/startup-skew.spec.ts`) rather than here.
    const allowed = new Set([
      'synthetic.ndjson',
      'degraded.ndjson',
      'bin',
      // `crash-init` is the other directory of things a spec reads from disk: the
      // Electron app `test/e2e/crash-init.spec.ts` launches, whose main process
      // drives the console's built crash wiring against the spec's loopback sink
      // (Task 2.1b fix round B). Like the stub under `bin/`, it is not a
      // recording and not a case: the `.ndjson` sweep above never looks inside
      // it, and what it is asserted at is the spec that runs it.
      'crash-init',
      // The `.license` siblings carry the two-line SPDX notice for the types
      // that have no comment syntax of their own (`.ndjson` and `.json`;
      // `internal/eeboundary`'s notice rule, counsel's text of 2026-10-27).
      // They are not fixtures and no case reads one: the `.ndjson` sweep above
      // matches on the `.ndjson` suffix and never sees one. The stub under
      // `bin/` carries its notice as a comment instead, because a shell script
      // has one.
      'synthetic.ndjson.license',
      'degraded.ndjson.license',
      'plan-status.json.license',
      'members.json.license',
      ...FIXTURE_CASES.map((name) => `${name}.ndjson.license`),
      // `screenshots` is the owner-run screenshot tool's data
      // (`test/fixtures/screenshots/`, ruling of 2026-10-20): a directory of
      // documents an e2e-shaped run feeds the built console, so the `.ndjson`
      // sweep above never looks inside it and this is where it is named. Its
      // own README says what is in it and `test/unit/screenshots.test.ts` holds
      // every document in it to the console's decoders.
      'screenshots',
      // `plan-status.json` is not a recording either (plan GV2.1): it is one
      // `plan status --json` document, written from the structs
      // (`internal/cli/plan_status.go`, `internal/plan/state.go`) so the plan
      // graph's decoder and its string-leaf walk have a document to run over.
      // It is JSON and not `.ndjson`, so the loader sweep above never reads it,
      // and it carries no redactor header to verify -- it is invented rather
      // than recorded, and `test/unit/schema.test.ts` is where its keys are
      // held to the Go structs.
      'plan-status.json',
      // `settings.json` is the third of those invented documents (the
      // settings-edit plan's C4, D1118): one `settings --json` document, written
      // from the structs (`internal/cli/settings_render.go`,
      // `internal/settings/registry.go`) so the Project tab's settings section
      // and the console's own rows have a document to run over -- the four rows
      // are the four cases the section turns on (a narrowing pencil, a widening
      // pencil, a key another writer owns, and a sensitive one that is never
      // drawn). **Invented means its values, not its spelling**: every member a
      // screen draws is spelled the way the CLI spells it.
      // `TestSettingsConsoleFixture` (`schemas/schemas_test.go`) holds it to
      // `schemas/settings.schema.json`, to the registry's own defaults, to the
      // rules one member keeps about another (a resolved row's `levels` and the
      // layer its `state` is the age of) and to `sensitive`; it restates the
      // narrowest-layer rule and the two refusals as a cross-check.
      // `TestSettingsConsoleFixtureOwnerAndWritable`
      // (`internal/cli/settings_console_fixture_test.go`) is the guard for the
      // three the read computes itself -- `target_layer`, `owner` and
      // `writable`, which a pencil is decided from (C2) -- and it asks the
      // functions that answer them. Between them, the e2e that draws
      // this document draws an answer the CLI could have given -- a fixture with
      // words no read prints, or a value no read renders, would prove the window
      // draws an impossible document. The members the schema leaves free strings
      // -- a block key's compact-JSON `value` among them -- are pinned beside it
      // in `test/unit/cli-stub.test.ts`. It is JSON and not `.ndjson`, so the
      // sweep above never reads it, and the e2e stub answers that read with it
      // (`test/fixtures/bin/fugaro`), which is where `test/unit/cli-stub.test.ts`
      // holds it to the console's decoder. Its `.license` sibling is listed
      // beside it, with the other `.json` ones.
      'settings.json',
      'settings.json.license',
      // `watch-parity.json` and `shortid_cases.json` are the short-run-ids
      // plan's SR10, and they are the fourth and fifth *invented* documents
      // rather than recordings: the first is one frame of `watch --json` beside
      // the plain text frame the same view draws, both recorded by the Go test
      // `internal/watch/console_parity_test.go` from watch's own renderers over
      // one fixed view (D1704's "when watch changes, the live tab follows", made
      // a test rather than a promise); the second is the console's copy of the
      // short-ID case table SR1 wrote (`internal/task/testdata/shortid_cases.json`),
      // held to it byte for byte by the same Go test so the two languages cannot
      // answer a case differently. Both are JSON and not `.ndjson`, so the sweep
      // above never reads them, and each is run over the console's own code by
      // a suite of its own: `test/unit/live-parity.test.ts` replays the frame
      // through the live tab's decoder and model, and `test/unit/shortid.test.ts`
      // answers every `short[]` and `display[]` case of the table with
      // `shared/shortid.ts` -- a table held equal and never run would prove only
      // that the two files match. Their `.license` siblings are listed beside
      // them, with the other `.json` ones.
      'watch-parity.json',
      'watch-parity.json.license',
      'shortid_cases.json',
      'shortid_cases.json.license',
      // `members.json` is the sixth invented document (the roles-and-scopes
      // plan's RS7): one `user ls --json` document, written from the structs
      // (`internal/cli/user_ls.go`) so the Members view's read has a document to
      // run over without a CLI. It is the fixture of the plan's own file list,
      // and it is the **only one here whose document is a roster**: every value
      // a screen draws -- a person as `access.Member` writes one, a role, a
      // canonical scope and the repositories a pattern matched on this machine --
      // is spelled the way the CLI spells it, and each array is seeded empty
      // rather than null, as `user_ls.go` seeds them. Its own pins in
      // `test/unit/schema.test.ts` hold every key of it, and of each object in
      // it, to the four structs of the read, both directions, and hold every
      // value to the grammar those writers implement. It is JSON and not `.ndjson`, so
      // the loader sweep above never reads it, and no arm of the e2e stub
      // answers with it yet: the view it is for is not built.
      'members.json',
      'members.json.license',
      // `accounts-pool-ls.json` is the seventh recorded document (the
      // model-credentials-routing plan's VS2, and I1's own clause): one
      // `accounts pool ls --json` document, written by that command's writer
      // (`internal/cli/accounts_pool.go`'s `writeAccountsPoolLsJSON`) from the
      // fixture installation I1's end-to-end test (`internal/cli/
      // chain_end_to_end_test.go`) migrates with `update`, over the marks,
      // usage and leases the fixture database holds after the run it makes. It
      // is a copy of `internal/cli/testdata/chain_e2e/accounts-pool-ls.json`,
      // which is the golden that test compares its own output against, so the
      // two cannot drift without that test failing. It carries the fixture
      // installation's own shared pool: the one account the migration put in
      // it, exhausted by the usage limit the run met, with the reset the answer
      // named and the usage the service counted -- and no headroom, which is
      // the figure the contract refuses to guess. It is JSON and not `.ndjson`,
      // so the sweep above never reads it, and no arm of the e2e stub answers
      // with it: the console operation its kind names (`accounts.pools`) is not
      // in the IPC allow-list yet -- the read belongs to the task that admits
      // the operation, and `manage-pools.test.ts` and `manage.spec.ts` feed
      // this document to the kind directly until it is.
      'accounts-pool-ls.json',
      'accounts-pool-ls.json.license',
      // `run-fallback.json` is the eighth recorded document (the
      // model-credentials-routing plan's VS1, and I1's own clause): one
      // `diagnose RUN --json` document, written by that command's writer
      // (`internal/cli/diagnose.go`'s `printDiagnosis`) from a run of the
      // fixture installation I1's end-to-end test migrates with `update` -- the
      // run's own gateway over that installation's credentials service, driven
      // through three stages, so everything about the routing in it is the
      // answer the run really got. It is a copy of
      // `internal/cli/testdata/chain_e2e/run-fallback.json`, which is the
      // golden that test compares its own output against. It carries the cases
      // that drawing turns on: a stage the shared pool served (the chain's
      // first source, so no fallback flag, and its dollars notional -- a
      // subscription paid for them), a stage the paid key served after the
      // pool's member met a usage limit (flagged, with the run's own
      // `fallback_usd` beside it), a stage no service-answered call was made
      // from at all (so it carries neither new member), and the run's switch
      // log: the one move the service wrote, from the pool's member to the
      // credential that answered, with its reason and the gateway's own
      // cache-miss estimate beside it. The other three shapes of a switch row
      // -- an empty `from`, a measured miss, an unmeasured one -- are written
      // inline in `run-source.test.ts`, because one hermetic run cannot produce
      // them together. It is JSON and not `.ndjson`, so the sweep above never
      // reads it, and no arm of the e2e stub answers with it:
      // `run-source.test.ts` feeds this document to `buildRunModel` directly.
      'run-fallback.json',
      'run-fallback.json.license',
      // `paused-run.json` is the model-credentials-routing plan's VS3
      // fixture, recorded at I2: one `watch --json` feed, built by
      // `internal/watch`'s own writer over the run
      // `internal/cli/pause_end_to_end_test.go` drives and held byte for byte
      // under `internal/cli/testdata/pause_e2e` (the copy is made from those
      // bytes the way the two I1 documents above are). Its `finished[]` carries
      // the four rows the paused drawing turns on -- the run that really
      // paused and was resumed (both `resume_at` and `resumed_by`), one still
      // standing (`resume_at` alone), one carrying neither, and one whose
      // `status` this build has never been taught, which must draw as unknown
      // rather than fail. The last three are the shapes one hermetic run cannot
      // produce at once, and they are the feed's beside the recorded row.
      // `run-paused.test.ts` feeds it to `decodeSnapshot` and to
      // `buildLiveModel` directly.
      'paused-run.json',
      'paused-run.json.license',
      // `plan-window.json` is the tenth invented document and the graph-window
      // slice's own (task C-WINDOW, D3533, D3534, D3545): one
      // `plan status --window --json` document, written from the shape its
      // contract fixes (`docs/console-fixes-late-nov/contract-window.md`) rather
      // than recorded, so the window's decoder has a document to run over before
      // `--window` exists in any CLI. Its values are this repository's own plan
      // -- the graph-window slice's open tasks, two cut points and a plan whose
      // every task is closed -- spelled the way `plan.IDFromPath` spells an id.
      // It is JSON and not `.ndjson`, so the sweep above never reads it, and
      // `test/unit/planwindow.test.ts` is where it is decoded, where its ids are
      // held to the argv grammar and where it is validated against
      // `schemas/plan-window.schema.json` -- the same schema GW2b's Go test
      // validates the real `--window` output against, so the stub and the CLI's
      // output are held to one document. The fixture stays hand-written: no Go
      // file writes into `console/` (I-WINDOW).
      'plan-window.json',
      'plan-window.json.license',
      // `orchestrator-map.json` is the console-fixes-dec plan's CL0 fixture:
      // one `fugaro orchestrator map --json` document, written from the Go
      // structs (`internal/orchestrator/mapdoc.go`) rather than recorded, so the
      // map decoder has a document to run over without a CLI. It carries both
      // node lists of D3712/D3718 -- the lease-active `nodes` and the wider
      // `orchestrators` -- where one orchestrator has no daemon and one is
      // unreadable, and both edge kinds over each. It is JSON and not `.ndjson`,
      // so the sweep above never reads it, and no arm of the e2e stub answers
      // with it: `schema.test.ts` feeds it to the map decoder directly and pins
      // every key of it against the structs.
      'orchestrator-map.json',
      'orchestrator-map.json.license',
      // `orchestrator-map-built.json` is the same plan's I-MAP fixture, and it
      // is *recorded* rather than hand-written: the map builder's own document
      // over one fixed fake database, written by
      // `ee/orchestrator/cli/map_test.go`'s `TestMapFixtureMatchesConsole`
      // (record it with `-update-orchestrator-map`). It carries a driven
      // orchestrator with running, queued, blocked and review items beside a
      // named one nobody drives and the dependency between them, so the two
      // sides of the tab -- CL1's open-work list and CL2's drawing -- meet over
      // a document this release really produces. It is JSON and not `.ndjson`,
      // so the sweep above never reads it, and `test/unit/coordinator.test.ts`
      // draws it.
      'orchestrator-map-built.json',
      'orchestrator-map-built.json.license',
      // `released-console-status.ts` is not a document but the pinned reader the
      // same task's acceptance asks for: console-v0.125.0's own expression for
      // a finished row's `status`, checked in so `run-paused.test.ts` can ask
      // the release whether it refuses the word `paused` (it does not) before
      // the pull request claims no `--json` format needs a version bump. It is
      // a `.ts` file for that reason and the sweep below never reads it.
      'released-console-status.ts',
      ...FIXTURE_CASES.map((name) => `${name}.ndjson`),
    ])
    const present = readdirSync(FIXTURE_DIRECTORY)
    expect(present.filter((name) => !allowed.has(name))).toEqual([])
    expect(present).toContain('synthetic.ndjson')
    // No assertion follows about the cases that are *missing*: the gap is
    // visible rather than implied (the directory shows which cases have no
    // file, and `console/README.md` names them and why), and a test that failed
    // while the gap was open would fail on the owner's own recordings' arrival —
    // an agent-written test that has to be deleted before the plan's follow-up
    // work can land.
  })
})

// The stub itself, run the way a spec runs it: `test/support/cliStub.ts`
// installs `test/fixtures/bin/fugaro` into a scratch directory beside the
// documents a spec seeds, and `test/e2e/managed.spec.ts` is the spec the two
// arms below are for. Here the same file is installed by hand, because what is
// under test is the arm and not the screen: the arms' argv is the console's
// spawn row (`src/main/spawn.ts`), and a row that changed without the arm
// changing with it would draw a refusal in a spec that is about something else.
const STUB = join(__dirname, '..', 'fixtures', 'bin', 'fugaro')

/** Ran is what one stub invocation answered. */
interface Ran {
  readonly status: number | null
  readonly stdout: string
  readonly stderr: string
}

/** install copies the stub into a scratch directory of this test's own. */
function install(): string {
  const directory = mkdtempSync(join(tmpdir(), 'fugaro-managed-stub-unit-'))
  copyFileSync(STUB, join(directory, 'fugaro'))
  return directory
}

/** run invokes the installed stub with these arguments.
 *
 * `sh` and not the file itself: the shebang is the fixture's, and a checkout
 * that lost the executable bit must not turn this test red for a reason that is
 * not the arm's answer. */
function run(directory: string, args: readonly string[]): Ran {
  const result = spawnSync('sh', [join(directory, 'fugaro'), ...args], { encoding: 'utf8' })
  return { status: result.status, stdout: result.stdout, stderr: result.stderr }
}

// MANAGED_DOCUMENT and POLICY_DOCUMENT are the two documents the arms answer
// with. They are the specs' own rather than committed (`test/e2e/managed.spec.ts`
// writes them from these same shapes), so they are deliberately the smallest
// thing the arms can print: what is under test here is *which* file an argv is
// answered from, and the screens' own decoders are held to the real documents in
// the specs that draw them.
const MANAGED_DOCUMENT = '{"managed":true,"retirements":{"version":1,"retire":[]}}'
const POLICY_DOCUMENT = '{"project":"e2e","policy":{"version":1}}'

/** seed writes the files an answering read needs -- the seeded project every
 * read is guarded by, and the two documents -- and answers the directory. */
function seed(): string {
  const directory = install()
  writeFileSync(join(directory, 'project.txt'), 'e2e\n')
  writeFileSync(join(directory, 'managed-status.json'), `${MANAGED_DOCUMENT}\n`)
  writeFileSync(join(directory, 'policy-show.json'), `${POLICY_DOCUMENT}\n`)
  return directory
}

describe('the e2e stub’s arms for the managed screens’ two reads', () => {
  it('answers `managed status --json` with the document seeded beside it, and logs the read', () => {
    const directory = seed()
    const answered = run(directory, ['managed', 'status', '--json', '--project', 'e2e'])
    expect(answered.status).toBe(0)
    expect(answered.stdout).toBe(`${MANAGED_DOCUMENT}\n`)
    // The line a spec waits on: the managed-state and retirements sections are
    // drawn from this one document, and a spec that has to know the read has
    // answered has nothing on screen to wait for until it has (the document is
    // what draws, and a slow one draws nothing at all).
    expect(readFileSync(join(directory, 'reads.log'), 'utf8')).toBe('managed status\n')
  })

  it('answers `project policy show --json` with its own document, and logs the read', () => {
    const directory = seed()
    const answered = run(directory, ['project', 'policy', 'show', '--json', '--project', 'e2e'])
    expect(answered.status).toBe(0)
    expect(answered.stdout).toBe(`${POLICY_DOCUMENT}\n`)
    expect(readFileSync(join(directory, 'reads.log'), 'utf8')).toBe('policy show\n')
  })

  it('takes the installation’s own two flags, and refuses a word neither arm carries', () => {
    const directory = seed()
    // `--config` is on both spawn rows and is a value like `--project`; the arm
    // holds it rather than reading it, because neither read's answer depends on
    // it. A value-less `--config` is refused by the arm, and a value-less
    // `--project` by the guard every arm shares -- both by name, so a spec that
    // sees either reads the argv it sent rather than `sh`'s.
    const configured = run(directory, [
      'managed',
      'status',
      '--json',
      '--config',
      '/tmp/console.yaml',
      '--project',
      'e2e',
    ])
    expect(configured.status).toBe(0)
    expect(configured.stdout).toBe(`${MANAGED_DOCUMENT}\n`)
    const valueless = run(directory, ['managed', 'status', '--json', '--project', 'e2e', '--config'])
    expect(valueless.status).toBe(2)
    expect(valueless.stderr).toContain("'managed status --json' was given '--config' with no value")
  })

  it('sleeps the seconds `managed-status-delay.txt` holds before it prints', () => {
    const directory = seed()
    writeFileSync(join(directory, 'managed-status-delay.txt'), '1\n')
    const started = Date.now()
    const answered = run(directory, ['managed', 'status', '--json', '--project', 'e2e'])
    const elapsed = Date.now() - started
    expect(answered.status).toBe(0)
    expect(answered.stdout).toBe(`${MANAGED_DOCUMENT}\n`)
    // `sleep 1` never returns early, so the lower bound is the half of this
    // that is not a race; the upper one is generous on purpose, because what is
    // under test is that the file is read at all -- `test/e2e/managed.spec.ts`
    // is the spec that depends on it, for "the four siblings are drawn while
    // the managed read is still out".
    expect(elapsed).toBeGreaterThanOrEqual(1_000)
    expect(elapsed).toBeLessThan(30_000)
  })

  it('refuses an argv the arm was not given, naming the two answers it holds', () => {
    const directory = seed()
    // A verb of either family that is not on the console's surface: the
    // allow-list sentence, which names **both** new answers -- the property a
    // spec's failure message is read for.
    for (const args of [
      ['managed', 'list', '--json', '--project', 'e2e'],
      ['managed', 'status', '--project', 'e2e'],
      ['project', 'show', '--json', '--project', 'e2e'],
      ['project', 'policy', 'publish', '--json', '--project', 'e2e'],
      ['project', 'policy', 'show', '--project', 'e2e'],
    ]) {
      const refused = run(directory, args)
      expect(refused.status, args.join(' ')).toBe(2)
      expect(refused.stderr, args.join(' ')).toContain("'managed status --json'")
      expect(refused.stderr, args.join(' ')).toContain("'project policy show --json'")
      expect(refused.stderr, args.join(' ')).toContain('and was asked for')
    }
    // A word inside the row's own argv: refused by the arm, which names the
    // argv it holds rather than the whole list. `--all` and `--delete` are the
    // two a reader would reach for -- the family's own verbs carry them -- so
    // they are the two pinned here.
    const extra = run(directory, ['managed', 'status', '--json', '--all', '--project', 'e2e'])
    expect(extra.status).toBe(2)
    expect(extra.stderr).toContain("'managed status --json' was asked for '--all'")
    const deletion = run(directory, [
      'project',
      'policy',
      'show',
      '--json',
      '--delete',
      '--project',
      'e2e',
    ])
    expect(deletion.status).toBe(2)
    expect(deletion.stderr).toContain("'project policy show --json' was asked for '--delete'")
  })

  it('refuses a read that names no project, or another one, whichever read it is', () => {
    const directory = seed()
    for (const args of [
      ['managed', 'status', '--json'],
      ['managed', 'status', '--json', '--project', 'other'],
      ['project', 'policy', 'show', '--json'],
      ['project', 'policy', 'show', '--json', '--project', 'other'],
    ]) {
      const refused = run(directory, args)
      expect(refused.status, args.join(' ')).toBe(2)
      expect(refused.stderr, args.join(' ')).toContain('was asked without --project e2e')
    }
  })

  it('refuses a read whose document was never seeded rather than inventing one', () => {
    const directory = install()
    writeFileSync(join(directory, 'project.txt'), 'e2e\n')
    const managed = run(directory, ['managed', 'status', '--json', '--project', 'e2e'])
    expect(managed.status).toBe(2)
    expect(managed.stderr).toContain('no managed status document is seeded beside this stub')
    const policy = run(directory, ['project', 'policy', 'show', '--json', '--project', 'e2e'])
    expect(policy.status).toBe(2)
    expect(policy.stderr).toContain('no policy document is seeded beside this stub')
  })
})
