// website/test/docs-hub.mjs — the docs hub (website plan, Task W1.7; reconciliation
// finding 37, decision D98, Global Constraint 6).
//
// The docs hub is the page that could most easily become a copy of the documentation it
// exists to point at: seven documents, each one tempting to summarise, and a summary is
// the copy that drifts first (finding 37). So the checks here are the mechanical form of
// "this is a hub", and the second is the one the task was written for:
//
//   1. **Every link resolves.** The hub points at GitHub, at the file it names, and both
//      halves of that URL have to be true in this checkout: the path has to be a file the
//      repository holds, and an anchor has to be a heading in that file. This is the
//      file-level half of W1.11's link check, run against the hub's own GitHub URLs.
//   2. **Nothing is copied.** No paragraph of more than one sentence that appears
//      verbatim in a document under `docs/` (or in `README.md`, which the hub also links)
//      may appear on the page, and no entry's own line may be a sentence of the document
//      it links. A page that restates a guide is a second copy of it: the one readers
//      land on, and the one no test can hold to the first.
//   3. **The generated reference is linked, not rendered** (the owner's preview feedback on
//      #1003, 2026-10-24). The CLI reference is generated from the command tree (W0.4) into
//      `website/content/cli-reference.md`, and the hub links that file like every other
//      guide; no command section of it is rendered on this page.
//   4. **The look is the site's, and not this page's** (the bold redesign of 2026-10-21,
//      the owner's approved home page in PR #779). The page is drawn in the shapes
//      `base.css` writes once for the whole site — the display scale, the accent's
//      gradient, the card — and the last case here reads the built markup and the page's
//      own stylesheet to hold it there: a headline with a size of its own or a card this
//      page painted itself is the page that stops looking like the site, which is the one
//      thing a redesign of one page can get wrong.
//   5. **The one entry that is a page of this site is the compatibility matrix** (the
//      compatibility matrix's plan, `docs/compatibility-matrix/implementation-plan.md` Task
//      CM2, with the owner's approval of the navigation entry of 2026-11-10). `/compatibility/`
//      is an entry of the same grid, and the entry count below is the repository's documents
//      plus it. It is a page and not a repository path because
//      `website/data/compatibility.yaml` — the file the page renders — is the build's copy of
//      the matrix, and a reader is owed the matrix. Its title is typed rather than read out of
//      a heading, which is the one exception to this page's "the title is the document's own"
//      (`src/pages/docs.astro` says why), and `website/test/compatibility-page.mjs` holds that
//      word to the page's own `<h1>` from the other side, so the two cannot drift apart.
//
// How it reads the page: `npm run check` builds the site and then runs every file in this
// directory, so the built HTML is in `website/dist/` by the time these cases run. Nothing
// here fetches: the GitHub URLs are checked against the files in this repository, not
// against the network (Global Constraint 4).

import { test } from 'node:test'
import assert from 'node:assert/strict'
import { existsSync, readFileSync, readdirSync } from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

// The page's own anchor rule, imported rather than re-written: a check that carries its own
// approximation of the rule it is checking agrees with the page's bug instead of catching
// it (the module's header says what the two approximations got wrong).
import { headingAnchor } from '../src/lib/github-slug.mjs'
import { cssDeclarations, cssRules } from './lib/html.mjs'

const SITE = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..')
const REPO = path.dirname(SITE)
const BUILT_PAGE = path.join(SITE, 'dist', 'docs', 'index.html')
const REFERENCE = 'website/content/cli-reference.md'

// The attribute the page carried on the section that held the rendered CLI reference, when it
// rendered one: its absence is part of what "linked, not rendered" means.
const REFERENCE_MARKER = `data-generated-document="${REFERENCE}"`

// The documents the hub is a hub for (the plan's Task W1.7, step 1), as repository paths
// with the anchor each entry names. The list is written here rather than derived from the
// page: a hub that quietly stopped linking a guide would otherwise pass the case below,
// and this list is the plan's, not the page's.
const LINKED = [
  'README.md#getting-started',
  'docs/gcp-setup.md',
  'docs/recipes.md',
  'docs/repo-settings.md',
  'docs/run-env.md',
  'docs/multi-model.md',
  'docs/git-providers.md',
  REFERENCE,
]

// The entries the hub carries that are pages of this site rather than documents of this
// repository — the compatibility matrix, and one entry today (item 5 above). It is written here
// for the reason `LINKED` is: a hub that quietly stopped linking the page would otherwise pass
// the count below, and this list is the plan's (Task CM2), not the page's. The entry's own
// title and path line are held to the page itself by `website/test/compatibility-page.mjs`,
// which reads this page's built HTML from the other side: the title against the page's `<h1>`,
// and the path line against the page's route, which is what this entry's link opens. Its
// `answers` line is the hub's own sentence like every other entry's — the line under a title is
// this page's summary of what a reader finds there, not the document's own prose — and nothing
// holds it to the page.
const HUB_PAGES = ['/compatibility/']

/** Every entry the hub carries: the repository's documents and the pages of this site. */
const ENTRIES = LINKED.length + HUB_PAGES.length

/** The built docs page: the artifact these cases are about. */
function builtPage() {
  assert.ok(
    existsSync(BUILT_PAGE),
    `${path.relative(REPO, BUILT_PAGE)} is not there, and this check reads the artifact rather than the source: run \`npm run check\`, which builds the site first, rather than this file alone`,
  )
  return readFileSync(BUILT_PAGE, 'utf8')
}

/** The hub's own markup: the whole page, since it renders no generated document. */
function hubMarkup(page) {
  assert.ok(!page.includes(REFERENCE_MARKER), 'the built page renders the generated CLI reference, and the hub links it instead')
  return page
}

/** A file of this repository, by its path relative to the repository root. */
function repoFile(relative) {
  const file = path.join(REPO, relative)
  assert.ok(existsSync(file), `${relative} is not a file in this repository, and the page links it`)
  return readFileSync(file, 'utf8')
}

/** One fact of `website/data/site.yaml`, read the way the site's pages read the file. */
function siteFact(key) {
  const match = new RegExp(`^${key}:\\s*(\\S+)$`, 'm').exec(repoFile('website/data/site.yaml'))
  assert.ok(match, `website/data/site.yaml carries no ${key}`)
  return match[1]
}

const HEADING = /^(#{1,6})\s+(.*)$/

/**
 * Every heading of a markdown file, as its depth, the text it renders as and the anchor it
 * is reachable at. The anchor comes from the same module the page imports
 * (`src/lib/github-slug.mjs`): this file used to carry its own approximation of GitHub's
 * rule, which is how a check comes to agree with the page's bug rather than with the
 * `id`s a reader's browser finds.
 */
function headingsOf(markdown) {
  return markdown
    .split('\n')
    .map((line) => HEADING.exec(line.trim()))
    .filter((match) => match !== null)
    .map((match) => ({ depth: match[1].length, text: match[2].trim(), anchor: headingAnchor(match[2]) }))
}

/**
 * The text a fragment of built HTML reads as: tags dropped, entities decoded, quotes
 * straightened and whitespace collapsed — the form both sides of the copied-prose
 * comparison are reduced to, so that the comparison is about the words and not about
 * which of the two spellings of an apostrophe each side happens to use.
 */
function normalise(html) {
  return html
    .replace(/<[^>]*>/g, ' ')
    .replace(/!?\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/[*_`]/g, '')
    .replace(/&nbsp;/g, ' ')
    .replace(/&lt;/g, '<')
    .replace(/&gt;/g, '>')
    .replace(/&quot;/g, '"')
    .replace(/&#39;/g, "'")
    .replace(/&amp;/g, '&')
    .replace(/[‘’]/g, "'")
    .replace(/[“”]/g, '"')
    .replace(/\s+/g, ' ')
    .trim()
}

/** The text of every paragraph the given markup renders. */
function paragraphsOf(html) {
  return [...html.matchAll(/<p\b[^>]*>([\s\S]*?)<\/p>/g)].map((match) => normalise(match[1]))
}

/**
 * The prose paragraphs of a markdown document: its blank-line-separated blocks, minus
 * headings, tables and fenced code, which are a document's structure rather than its
 * prose. A paragraph shorter than six words is kept out of the comparison below: phrases
 * ("Usage:" notes, a two-word line) recur across documents legitimately, and matching them
 * would make this a check about English rather than about copying.
 */
function markdownParagraphs(markdown) {
  const blocks = []
  let block = []
  let fenced = false
  const flush = () => {
    if (block.length > 0) blocks.push(block)
    block = []
  }
  for (const line of markdown.split('\n')) {
    const trimmed = line.trim()
    if (trimmed.startsWith('```')) {
      fenced = !fenced
      flush()
      continue
    }
    if (fenced) continue
    if (trimmed === '' || HEADING.test(trimmed) || trimmed.startsWith('|') || /^-{3,}$/.test(trimmed)) {
      flush()
      continue
    }
    block.push(trimmed.replace(/^([-*+]|\d+\.)\s+/, ''))
  }
  flush()
  return blocks.map((lines) => normalise(lines.join(' '))).filter((paragraph) => paragraph.split(/\s+/).length >= 6)
}

/** How many sentences a paragraph holds, by the punctuation a reader would count. */
function sentences(paragraph) {
  return paragraph.split(/(?<=[.!?])\s+/).filter((sentence) => sentence.trim() !== '').length
}

/** Every markdown document of this repository under the given directory. */
function markdownUnder(dir) {
  const found = []
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const file = path.join(dir, entry.name)
    if (entry.isDirectory()) found.push(...markdownUnder(file))
    else if (entry.name.endsWith('.md')) found.push(file)
  }
  return found.sort()
}

test('every guide the hub links is a file in this repository, at the anchor it names', () => {
  const page = builtPage()
  const repository = siteFact('repository')
  const prefix = `${repository}/blob/HEAD/`

  const hrefs = [...page.matchAll(/href="([^"]*)"/g)].map((match) => match[1])
  const linked = hrefs.filter((href) => href.startsWith(prefix))
  assert.ok(linked.length > 0, `the docs page links no document of ${repository}: the hub's whole job is to point at the guides this repository holds`)

  for (const href of linked) {
    const [relative, anchor] = href.slice(prefix.length).split('#')
    const markdown = repoFile(relative)

    if (anchor === undefined) continue
    const anchors = headingsOf(markdown).map((heading) => heading.anchor)
    assert.ok(
      anchors.includes(anchor),
      `${path.relative(REPO, BUILT_PAGE)} links ${relative}#${anchor}, and ${relative} has no heading at that anchor (it has ${anchors.join(', ')}): a link to a section that was renamed is a 404 for a reader, and the hub is a hub or it is a copy`,
    )
  }
})

test("the hub links every guide the plan names, by URL built from site.yaml's repository", () => {
  const page = builtPage()
  const repository = siteFact('repository')
  const prefix = `${repository}/blob/HEAD/`

  const relative = [...page.matchAll(new RegExp(`href="${prefix.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}([^"]*)"`, 'g'))].map((match) => match[1])
  assert.deepEqual(
    relative.slice().sort(),
    LINKED.slice().sort(),
    `the docs page links ${JSON.stringify(relative.sort())} and the hub's guides are ${JSON.stringify(LINKED.slice().sort())}: the entry for a guide is added with the guide, and an entry whose file moves changes here in the same commit`,
  )

  // The generated reference is one of those links, and no part of it is on this page.
  assert.ok(!page.includes('href="#cli-reference"') && !/id="cli-reference"/.test(page), 'the hub still points at a rendered CLI reference on this page, and it links the generated file instead')

  // And the entries that are pages of this site rather than repository files: one card, one
  // route, and the route the plan names. The repository's documents are held above by
  // `LINKED`, which is the same rule for the entries whose link leaves the site, and neither
  // list may be emptied by a page that stopped carrying an entry.
  const routes = [...page.matchAll(/<li class="guide\b[^"]*">([\s\S]*?)<\/li>/g)]
    .map((match) => /href="(\/[^"]*)"/.exec(match[1])?.[1] ?? '')
    .filter((href) => href !== '')
  assert.deepEqual(
    routes.slice().sort(),
    HUB_PAGES.slice().sort(),
    `the docs page links the pages ${JSON.stringify(routes.slice().sort())} and the hub's page entries are ${JSON.stringify(HUB_PAGES.slice().sort())}: the entry for a page of this site is added with the page (the compatibility matrix's plan, Task CM2), and an entry whose route moves changes here in the same commit`,
  )

  // Every absolute URL the page prints is composed from a fact rather than typed: the
  // repository from site.yaml, the canonical origin from site.yaml, and a host the site's
  // own list admits (the same list W1.11's link check resolves against).
  const allowed = [...repoFile('website/data/site.yaml').matchAll(/^\s+-\s+(\S+)$/gm)].map((match) => match[1])
  const hosts = [...page.matchAll(/(?:href|src)="(https?:\/\/[^"]*)"/g)].map((match) => new URL(match[1]).host)
  for (const host of hosts) {
    assert.ok(allowed.includes(host), `the docs page points a reader at ${host}, which website/data/site.yaml's allowed_hosts (${allowed.join(', ')}) does not admit`)
  }
})

test('the docs page repeats no prose from a document it links', () => {
  const page = builtPage()
  const hub = hubMarkup(page)
  const hubText = normalise(hub)

  // (1) No paragraph of more than one sentence that appears verbatim in a document under
  // `docs/` — or in README.md, which the hub's first entry is a section of. One sentence
  // is a phrase a hub may legitimately carry (a title, a name); a whole paragraph is a
  // copy, and the copy is the one that drifts (finding 37, D98).
  const documents = [...markdownUnder(path.join(REPO, 'docs')), path.join(REPO, 'README.md')]
  const copied = []
  for (const document of documents) {
    for (const paragraph of markdownParagraphs(readFileSync(document, 'utf8'))) {
      if (sentences(paragraph) < 2) continue
      if (hubText.includes(paragraph)) copied.push({ document, paragraph })
    }
  }
  assert.equal(
    copied.length,
    0,
    copied.length === 0
      ? ''
      : `docs page repeats a sentence from ${path.relative(REPO, copied[0].document)}: ${JSON.stringify(copied[0].paragraph.slice(0, 160))}. The hub links a document; it never restates one (finding 37, D98, Global Constraint 6)`,
  )

  // (2) And the hub's own line about a guide is the hub's own: an entry's line must not be
  // a sentence of the document that entry links. This is what keeps "link, do not copy"
  // true for the one line each entry is allowed to carry.
  // The entry's element, by the class that marks it rather than by the whole attribute: the
  // bold look gives every card the site's shared `card` class beside the hub's own `guide`
  // (the redesign of this page, 2026-10-21), and a reader that wanted `class="guide"` exactly
  // would find no entry at all and pass this case on an empty reading.
  const entries = [...hub.matchAll(/<li class="guide\b[^"]*">([\s\S]*?)<\/li>/g)].map((match) => ({
    href: /href="([^"]*)"/.exec(match[1])?.[1] ?? '',
    answers: normalise(/<p class="answers">([\s\S]*?)<\/p>/.exec(match[1])?.[1] ?? ''),
  }))
  assert.equal(entries.length, ENTRIES, `the built page carries ${entries.length} hub entries and the hub's guides, the reference and its ${HUB_PAGES.length} page(s) are ${ENTRIES}`)

  const repository = siteFact('repository')
  for (const entry of entries) {
    if (!entry.href.startsWith(`${repository}/blob/HEAD/`)) continue
    const relative = entry.href.slice(`${repository}/blob/HEAD/`.length).split('#')[0]
    const document = normalise(repoFile(relative))
    for (const sentence of entry.answers.split(/(?<=[.!?])\s+/)) {
      const probe = sentence.trim()
      if (probe.split(/\s+/).length < 6) continue
      assert.ok(
        !document.includes(probe),
        `docs page repeats a sentence from ${relative}: ${JSON.stringify(probe)}. The entry about a guide says what the guide answers in the hub's own words; the guide's own sentence is the guide's to make (finding 37, D98)`,
      )
    }
  }
})

test('the hub links the generated CLI reference and renders none of it', () => {
  const page = builtPage()
  const markdown = repoFile(REFERENCE)
  const ids = new Set([...page.matchAll(/id="([^"]*)"/g)].map((match) => match[1]))
  const rendered = headingsOf(markdown)
    .filter((heading) => heading.depth <= 2)
    .map((heading) => heading.anchor)
    .filter((anchor) => ids.has(anchor))
  assert.deepEqual(rendered, [], `the built page carries ${JSON.stringify(rendered)}, which are ${REFERENCE}'s own sections: the hub links the reference and does not render it (the owner's preview feedback on #1003, 2026-10-24)`)
  assert.ok(page.includes(`/blob/HEAD/${REFERENCE}"`), `the hub does not link ${REFERENCE}`)
})

test('the docs page states one h1 of its own', () => {
  const page = builtPage()

  const h1s = [...page.matchAll(/<h1\b[^>]*>([\s\S]*?)<\/h1>/g)].map((match) => normalise(match[1]))
  assert.deepEqual(h1s, ['Documentation'], `the built page carries ${h1s.length} h1 headings (${JSON.stringify(h1s)}), and a page of the site carries one: the hub's own title (W1.11 asserts the same over every page)`)
})

test("the anchor rule the hub links by is GitHub's own, not an approximation of it", () => {
  // The cases below are the three details an approximation gets wrong, and each one is a
  // heading a guide could carry tomorrow: an underscore (dropped by a rule that treats
  // `\w` as the alphabet), a markdown link (unwrapped by a rule that reads the rendered
  // text and left alone by one that reads the line), and a run of spaces or a tab (where
  // only U+0020 is a hyphen and nothing is collapsed). `src/lib/github-slug.mjs` is the one
  // place the rule is written, and the cases above resolve every anchor the hub links
  // through it.
  assert.equal(headingAnchor('`fugaro_run_id` in the ledger'), 'fugaro_run_id-in-the-ledger', 'an underscore is a character GitHub keeps in a heading anchor')
  assert.equal(headingAnchor('The hub — and the guides'), 'the-hub--and-the-guides', 'an em dash is punctuation GitHub drops, and the spaces around it stay')
  assert.equal(headingAnchor('[Getting started](#getting-started)'), 'getting-started', 'a markdown link anchors at its text, which is what GitHub renders')
  assert.equal(headingAnchor('A  B'), 'a--b', 'each space becomes one hyphen: two spaces are two hyphens, not one')
  assert.equal(headingAnchor('x\ty'), 'xy', 'a tab is not a space, and does not become a hyphen')
  assert.equal(headingAnchor("Requirements: the C# toolchain"), 'requirements-the-c-toolchain', 'the punctuation of a heading is dropped and the letters around it are not')

  // The two files that need the rule import this one: a page that resolved its own links by
  // one rule and was checked by another is how the check came to agree with the bug.
  for (const file of ['src/pages/docs.astro', 'test/docs-hub.mjs']) {
    assert.match(repoFile(`website/${file}`), /from '.*github-slug\.mjs'/, `${file} does not import the shared anchor rule, so it carries a second copy of it`)
  }
})

// ---------------------------------------------------------------------------------------
// The bold look (the owner's approved home page, the foundation PR #779; the owner's brief of
// 2026-10-21 for this page).
//
// The redesign of the site is a set of shapes written once in `base.css` — the display scale,
// the gradient, the card — and the whole point of writing them once is that a page uses them
// rather than a shape of its own: a page that drew its own headline size or its own card box
// would be the page that stops looking like the rest of the site, which is the thing the
// owner's redesign is for. That is the property this case holds, and it is checkable where
// the look is not (no gate here can see a page): the classes the built markup carries, and
// the declarations the page's own stylesheet does NOT make.
//
// **What "the page's own stylesheet" means here, and why it is read by name rather than by
// spelling.** The page's rules are the ones that carry a class this page writes, and a rule
// that re-declares a shared shape writes it under *some* selector naming that class —
// `.docs-title{font-size:1rem}` and `.guides .guide{background:…}` are the same defect as the
// bare `.guide{background:…}` and the same defect as a headline with a size of its own. A
// reading that looked for one exact selector string would pass all three, which is a gate
// holding a spelling rather than the property. So the reader below takes every rule whose
// selector names the class as a token, and the case refuses the type properties on the
// headings and the box properties on anything that names a guide.
//
// A gate whose refusal has never been seen to fire is a gate nobody knows the shape of, so
// each assertion below was mutation-proved on the built page: dropping `display-xl` from the
// headline, dropping the gradient's `span`, dropping `card` from an entry, writing a `background` into the page's own
// `.guide` rule, writing one into a `.guides .guide` rule (a selector the earlier reading did
// not look at), and writing `font-size: 1rem; font-weight: 400` into `.docs-title` each fail
// here, naming the page.

/** The built page's own stylesheet: Astro inlines the site's CSS into one `<style>` block. */
function pageStylesheet(page) {
  const blocks = [...page.matchAll(/<style\b[^>]*>([\s\S]*?)<\/style>/g)].map((match) => match[1])
  assert.ok(blocks.length > 0, `${path.relative(REPO, BUILT_PAGE)} carries no stylesheet, so the case below would read nothing`)
  return blocks.join('\n')
}

/**
 * Every declaration the built page's stylesheet makes in a rule whose selector **names**
 * `name` as a class — any such rule, not only the one whose whole selector is that class.
 *
 * The difference is between a property and a spelling. A page that gives its headline a size
 * of its own, or paints a card it did not own, writes the defect under whatever selector
 * reaches the element: `.docs-title{font-size:1rem}` and `.guides .guide{background:…}` are
 * the page's own shape exactly as `.guide{background:…}` is, and a reading that looked for one
 * exact selector string would call all of them clean. The class is matched as a whole token,
 * so `.guides` — the grid that holds the cards — is not a rule about a guide.
 */
function declarationsNaming(css, name) {
  const token = new RegExp(`\\.${name}(?![\\w-])`)
  return cssRules(css)
    .filter((rule) => token.test(rule.selector))
    .flatMap((rule) => cssDeclarations(rule.body))
}

test("the hub is drawn in the site's shared bold look, and gives the page no shape of its own", () => {
  const page = builtPage()

  // The headline: the display scale's largest step — `base.css`'s `.display-xl`, the same
  // class the homepage's hero carries — with the accent's gradient on the whole of the word.
  // The text inside the gradient is the page's own title and nothing else, so a redesign that
  // wrapped a second word into the headline (or left part of the title outside the gradient)
  // is a change to what the page says, which no styling may make.
  const heading = /<h1\b([^>]*)>([\s\S]*?)<\/h1>/.exec(page)
  assert.ok(heading, `${path.relative(REPO, BUILT_PAGE)} carries no h1, and the hub's headline is the page's own title`)
  assert.match(heading[1], /(?:^|\s)class="[^"]*\bdisplay-xl\b[^"]*"/, `the hub's h1 carries ${JSON.stringify(heading[1])} and no display step: the headline is \`base.css\`'s \`.display-xl\` written once for the site, not a size this page invents (the bold look, PR #779)`)
  assert.match(heading[2], /<span class="gradient-text">/, "the hub's headline carries no gradient: the accent's gradient is `base.css`'s `.gradient-text`, and the headline is where the bold look puts it")
  assert.equal(
    normalise(heading[2]),
    'Documentation',
    `the hub's headline reads ${JSON.stringify(normalise(heading[2]))} inside its gradient and the page's title is "Documentation": the gradient is the headline's own word and not a place for a second one`,
  )

  // The section heading: the display scale's middle step, the same class the homepage's
  // section headings carry.
  const guidesHeading = /<h2\b([^>]*)>/.exec(page)
  assert.ok(guidesHeading, `${path.relative(REPO, BUILT_PAGE)} carries no h2, and the guides section is headed`)
  assert.match(guidesHeading[1], /(?:^|\s)class="[^"]*\bdisplay-md\b[^"]*"/, `the Guides heading carries ${JSON.stringify(guidesHeading[1])} and no display step: a section's heading is the display scale's middle step, written once for the site`)

  // Every entry is one of the site's cards: `base.css`'s `.card`, which is what makes a card
  // on this page the same box as a card on any other.
  const entries = [...page.matchAll(/<li class="([^"]*)">/g)].map((match) => match[1]).filter((classes) => /\bguide\b/.test(classes))
  assert.equal(entries.length, ENTRIES, `the built page carries ${entries.length} guide entries and the hub's guides, the reference and its ${HUB_PAGES.length} page(s) are ${ENTRIES}`)
  for (const classes of entries) {
    assert.match(classes, /(?:^|\s)card(?:\s|$)/, `a guide entry carries ${JSON.stringify(classes)} and not the site's shared \`card\` class: the bold look's card is written once in \`base.css\`, and a card this page drew itself is the page that stops looking like the site`)
  }

  // And the page writes none of those shapes out by hand. A rule of this page's may place a
  // heading — its margins, its measure — and may not set its type: the size, the face, the
  // weight, the tracking, the leading and the balance are the display scale's, written once in
  // `base.css`. The property is the same one the two assertions above hold in the markup, read
  // where the markup cannot show it: the page's own stylesheet.
  const css = pageStylesheet(page)
  const type = new Set(['font-family', 'font-size', 'font-weight', 'letter-spacing', 'line-height', 'text-wrap'])
  for (const [name, what] of [
    ['docs-title', "the headline"],
    ['docs-heading', 'a section heading'],
  ]) {
    const declared = declarationsNaming(css, name).filter(([property]) => type.has(property))
    assert.deepEqual(
      declared,
      [],
      `the page's own \`.${name}\` rule declares ${JSON.stringify(declared.map(([p, v]) => `${p}: ${v}`))}: the type of ${what} is the display scale's — \`base.css\`'s \`.display-xl\`/\`.display-md\` — and a size, a weight or a tracking written here is the page's own shape, which is the one thing a redesign of one page can get wrong (the bold look, PR #779). A rule of this page's may place a heading and may not set its type`,
    )
  }

  // The card's box (its fill, its hairline, its corner and its padding) is `.card`'s, so no
  // rule of this page's that names a guide may paint one — whichever way it names it.
  const painted = new Set(['background', 'background-color', 'background-image', 'border', 'border-radius', 'padding'])
  const drawn = declarationsNaming(css, 'guide').filter(([property]) => painted.has(property))
  assert.deepEqual(
    drawn,
    [],
    `the page's own rules for its guides declare ${JSON.stringify(drawn.map(([p, v]) => `${p}: ${v}`))}: the card's fill, hairline, corner and padding are \`base.css\`'s \`.card\` on this page as on every other, and a page that paints its own box is the drift the shared look exists to stop`,
  )
})

test('the anchors the hub links name headings that are unique in their file', () => {
  // github-slug.mjs has no `-1` suffix for a repeated heading, so a link to one would
  // anchor at the first occurrence by GitHub's rule only by luck. The hub links unique
  // headings only, and this fails the day one of them stops being unique.
  for (const link of LINKED.filter((entry) => entry.includes('#'))) {
    const [file, anchor] = link.split('#')
    const count = headingsOf(repoFile(file)).filter((heading) => heading.anchor === anchor).length
    assert.equal(count, 1, `${file} has ${count} headings anchored at #${anchor}: the hub links it and the slug rule has no duplicate suffix`)
  }
})
