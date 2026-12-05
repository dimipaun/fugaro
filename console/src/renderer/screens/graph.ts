// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// The dependency graph screen: GV2.3a's model on a canvas GV2.2's worker placed
// (console GV2.3b; the owner's dependency graph spec §3 and its addendum §3,
// docs/console-dependency-graph/).
//
// **This screen reads, and it draws.** It reads `plan.status` through GV2.1's
// operation and the live feed through the read the Live screen already makes,
// and it writes nothing anywhere: no new IPC operation, no spawn row, no flag
// and no preload method. The one thing it does that no screen before it did is
// lay a picture out in a worker (GV2.2's client, GV2.3a's cache), and the whole
// of this file's structure follows from that: the model and the positions are
// inputs, the state a person chose is this file's, and the drawing is a function
// of the three.
//
// **Why SVG, and why no coordinate is ever a style.** A box's place is a *number
// the engine answered*, and neither of the two ways a console could write one is
// open: an inline style is refused by the policy (`style-src 'self'` backs no
// inline style, and `screen-literals.test.ts` refuses the `style` property
// anywhere under `src/renderer`), and a `data-*` attribute cannot be read as a
// length by CSS. So the picture is drawn as **SVG geometry** -- a coordinate is
// an SVG *attribute* here (`transform`, `x`, `y`, `width`, `height`, `d`,
// `viewBox`), which is a value on an element and not a style. The factory
// therefore has to make elements in the SVG namespace: `GraphFactory` is the one
// interface this screen widens, and `entry.ts`'s `domSurface` is the one place
// that implements it.
//
// **Every string a document wrote goes through the model's sanitized value.**
// GV2.3a hands this screen `Sanitized` values and never a raw document string, so
// the screen's own writer (`drawInto`) has two outcomes and no third: the text
// the sanitizer drew, or the console's `n/a` with the reason in the `title` --
// the same two doors `putText` has, for a value that has already been through it
// once. A card cuts a title again for its own width
// (`GRAPH_NODE_TITLE_CODE_POINTS`), and the cut is marked; the whole title is
// still drawn in the list view.
//
// **No state is a colour.** Design §3.5, and the §3.9 amendment's own second
// rule: every state this screen paints is painted *beside its word* -- the word
// is an element of its own (`graph-node-word`, carrying `data-word`), and the
// stylesheet may colour it. That is also why the graph is readable in forced
// colours, where every fill and stroke is replaced by the system's: what still
// distinguishes a blocked node from a ready one is `stroke-dasharray`, and what
// still distinguishes a critical edge is `stroke-width`, neither of which forced
// colours touches.
//
// **The motion is the stylesheet's, and this file draws what it is drawn on.** GV2.4's
// comet, the pulse and the flow are three keyframes in `theme/screens.css`, all of them
// under `section.graph svg`; what this file adds for them is the hook the pulse selects
// (`data-critical`) and the two `aria-hidden` marks they move. No keyframe is in this file,
// and every state here is still the drawing the stylesheet's reduced-motion arm leaves.
//
// **No pull request link, and that is the design's ruling rather than an
// omission.** A node draws its pull request **number as text** and offers no
// destination at all: design §5.1 rule 2 and gap 7 -- "no document names a
// provider" -- are why the console has no URL to build, and the plan's own node
// carries a number and no URL. The number's own tooltip says so, in the console's
// words, so a reader who clicks it is told why nothing happened rather than left
// guessing. `GRAPH_PR_NO_LINK_REASON` is the same sentence `live.ts` and `run.ts`
// draw, and `graph.test.ts` holds the three equal.

import { UNAVAILABLE_MARK, formatReading, unavailable } from '../../shared/availability'
import type { Reading, Unit } from '../../shared/availability'
import { BUSY_SLOT_CLASS } from '../section'
import { stageTimer } from '../perf'
import type { StageTimer } from '../perf'
import { sanitizeText } from '../../shared/sanitize'
import type { Sanitized } from '../../shared/sanitize'
import type { GraphView, PlanEstimateView, PlanNodeView, PlanRangeView, PlanStatusView, RunView } from '../../shared/schema'
import { MIN_ENDING, shortRun } from '../../shared/shortid'
import type { ElementLike } from '../app'
import { LayoutClient } from '../graph/layout-client'
import type { LayoutGraph, LayoutRequest, Positions, RouteSection, WorkerLike } from '../graph/layout-client'
import { WORKER_URL } from '../graph/layout-client'
import { GraphLayout, edgeKey, nodeKey, structureHash } from '../graph/layout'
import { STATE_WORDS, buildGraphModel, buildScopeModel, buildWindowModel } from '../graph/model'
import { GRAPH_SCOPE_FROM_PLAN } from '../graph/model'
import type {
  GraphColumn,
  GraphModel,
  GraphNode,
  GraphPlan,
  GraphRelease,
  GraphTab,
  GraphTabOption,
  StateWord,
  WindowExpand,
  WindowPage,
} from '../graph/model'
import type { PlanWindowDocument } from '../../shared/planwindow'
import type { ScopeBox, ScopeLane, ScopeModel, ScopeNeed, ScopeNode, ScopeRelease, ScopeSource } from '../graph/model'
import { MOVE_OPEN_CLASS, MOVE_OPEN_LABEL, moveSheet } from '../graph/move'
import type { MoveSheet, MoveTarget } from '../graph/move'
import { disabledWrite } from '../writes'

// ---------------------------------------------------------------------------
// The factory
// ---------------------------------------------------------------------------

/**
 * ScreenElement is the narrow element a screen draws into: a text slot and
 * attributes (design §5.1 rules 1, 2 and 7). It is declared here as well as in
 * `live.ts`, `spend.ts`, `projects.ts` and `run.ts` because the five screens are
 * siblings and none owns another.
 */
export interface ScreenElement extends ElementLike {
  readonly tag: string
  append(child: ScreenElement): void
  childNodes(): readonly ScreenElement[]
}

/** ScreenFactory is where elements come from, in the HTML namespace. */
export interface ScreenFactory {
  create(tag: string): ScreenElement
}

/**
 * GraphFactory is a `ScreenFactory` that can also make an element in the **SVG**
 * namespace.
 *
 * It is a second method rather than a flag on the first because the two
 * namespaces are two different calls in the DOM (`createElement` and
 * `createElementNS`), and because widening `create` would make every screen's
 * factory answer a question four screens never ask. `domSurface` implements
 * both; a test's factory implements both; nothing else does.
 */
export interface GraphFactory extends ScreenFactory {
  createNS(tag: string): ScreenElement
}

/** SVG_NAMESPACE_URI is the namespace the picture's geometry is made in. It is
 * not a URL the console fetches: the string is the namespace's name, and a
 * browser resolves it locally. `entry.ts`'s `createNS` names this constant
 * rather than a second copy of the literal. */
export const SVG_NAMESPACE_URI = 'http://www.w3.org/2000/svg'

// ---------------------------------------------------------------------------
// The screen's own words, and its constants
// ---------------------------------------------------------------------------

/** GRAPH_THEMES is the set of themes this screen is drawn for, the same two the
 * other screens name: the tokens carry both sets and `data-theme` is how one
 * reaches the document. */
export const GRAPH_THEMES = Object.freeze(['light', 'dark'] as const)

/** GraphTheme is one of them. */
export type GraphTheme = (typeof GRAPH_THEMES)[number]

/** GRAPH_TITLE is the screen's heading. It is the console's own phrase and not
 * the checkout's: the document carries no repository name this screen draws. */
export const GRAPH_TITLE = 'dependency graph'

/** GRAPH_VIEWS are the two drawings of one model a person may choose between:
 * the canvas, and the list (the reconciliation's F25 -- an SVG picture needs a
 * non-visual equivalent). */
export const GRAPH_VIEWS = Object.freeze(['graph', 'list'] as const)

/** GraphViewName is one of them. */
export type GraphViewName = (typeof GRAPH_VIEWS)[number]

/**
 * GRAPH_VIEW_LABELS is what the view switch says, keyed by the view that is
 * **on screen**: the button is a switch rather than a tab strip, so its label
 * names the drawing a click would put up, and `GRAPH_VIEW_NAMES` below is what
 * the button's own `title` says the drawing it names is. One button and not a
 * second tablist: design §4.3 gives the keyboard behaviour to the navigation and
 * the rail, and a third tablist would need it too for one pair of words.
 */
export const GRAPH_VIEW_LABELS: Readonly<Record<GraphViewName, string>> = Object.freeze({
  graph: 'List view',
  list: 'Graph view',
})

/** GRAPH_VIEW_NAMES is the two drawings' own names, for the button's `title`:
 * "List view" is what a click does, and this is what it is. */
export const GRAPH_VIEW_NAMES: Readonly<Record<GraphViewName, string>> = Object.freeze({
  graph: 'switch to the list view of this graph',
  list: 'switch to the graph view of this graph',
})

/** GRAPH_REFRESH_LABEL is the operator's own refresh, which is the second of the
 * three moments the read is made at. */
export const GRAPH_REFRESH_LABEL = 'Refresh'

/** GRAPH_FIT_LABEL is the fit-to-screen button (the spec's navigation
 * paragraph): it puts the whole picture back in the frame. */
export const GRAPH_FIT_LABEL = 'Fit to screen'

/** GRAPH_CHIP_MARK is the mark a finished release's chip carries beside its
 * name, which is what makes the chip a *finished* one in a picture read without
 * colour. */
export const GRAPH_CHIP_MARK = '✓'

/** GRAPH_NOT_SHOWN_SINGULAR and GRAPH_NOT_SHOWN_PLURAL are the note's two
 * forms. The note is drawn only when the model dropped something, and it names
 * the count rather than the things: a bound that dropped a task is a fact about
 * the picture, and the tasks are exactly what is not on it. */
export const GRAPH_NOT_SHOWN_SINGULAR = 'more task is not drawn'
export const GRAPH_NOT_SHOWN_PLURAL = 'more tasks are not drawn'

/** GRAPH_NO_PLANS is what a picture with nothing in it says. An installation
 * whose checkout holds no plan artifact is not an error and not a broken read:
 * it is a graph with nothing in it, and the console says which of the two it
 * is. */
export const GRAPH_NO_PLANS = 'this checkout has no plan the console can draw'

/** GRAPH_NO_CANVAS is what the list says above itself when the canvas could not
 * be drawn: the layout worker refused the graph, or answered something this
 * client would not draw. The model is still a graph and the list is still true,
 * so the drawing falls back to the list and says why rather than showing an
 * empty frame. */
export const GRAPH_NO_CANVAS = 'the layout worker did not place this graph, so it is drawn as a list'

/**
 * GRAPH_ESTIMATE_READY, GRAPH_ESTIMATE_MINUTES and GRAPH_ESTIMATE_NO_HISTORY are
 * the words of a plan's estimate, and they are the CLI's own: `fugaro plan
 * status` prints the same line about the same block (`internal/cli/plan.go`,
 * `planEstimateLine`), so a person reading a terminal and a person reading this
 * screen read one estimate and not two. What is this screen's is how the figures
 * between them are drawn -- through `formatReading`, the console's only
 * formatter (the estimates plan's S4, D2714).
 */
export const GRAPH_ESTIMATE_READY = 'ready in'
export const GRAPH_ESTIMATE_MINUTES = 'min'
export const GRAPH_ESTIMATE_NO_HISTORY = 'no history yet for'

/** GRAPH_ESTIMATE_TASK and GRAPH_ESTIMATE_TASKS are that sentence's own last
 * word, singular on the one task the CLI's line would print `1 task` for. */
export const GRAPH_ESTIMATE_TASK = 'task'
export const GRAPH_ESTIMATE_TASKS = 'tasks'

/** GRAPH_ESTIMATE_RANGE stands between the two ends of a range: the en dash the
 * CLI's own line prints, and **not** the em dash `availability.ts` keeps for a
 * gap -- a range and a stopped series are two different facts, and one mark for
 * both would read a range as a gap. */
const GRAPH_ESTIMATE_RANGE = '–'

/**
 * GRAPH_ESTIMATE_COST_HIDDEN_WORD is what the cost half of a plan's estimate
 * says in a console's **reduced mode**: this line carries the plan's money, and
 * `spend` is one view of `REDUCED_VIEWS` (`shared/version.ts`), so a console
 * that cannot vouch for the CLI's money fields withholds the figure rather than
 * draw one it cannot stand behind. The gate is asked by the caller --
 * `entry.ts`, exactly as it asks it for the Live screen's caps.
 *
 * It is the family's own sentence, the one `live.ts`'s `LIVE_CAPS_HIDDEN_WORD`
 * ends with: one console with one reduced mode withholding figures in two
 * places under two shapes would read as two modes. It is a second copy rather
 * than an import for the reason that one is: the screens are siblings and none
 * owns the others.
 *
 * **The ready-by range is not withheld.** Minutes are not money and no mode
 * hides them, so a reduced console still says when the plan's work is ready.
 */
export const GRAPH_ESTIMATE_COST_HIDDEN_WORD =
  'the plan’s cost is withheld for the installation this console is driving'

/** GRAPH_NO_RUN is a node the plan gave no run: the join `plan status` makes
 * found none, so there is nothing to open. */
export const GRAPH_NO_RUN = 'this task has no run in this read of the plan'

/** GRAPH_NO_RUN_LISTED is a suffix no run in the console's runs list ends with:
 * the run the plan knew about is not in the list this console read. */
export const GRAPH_NO_RUN_LISTED = 'no run in this console’s run list ends with this task’s run suffix'

/** GRAPH_RUN_AMBIGUOUS is a suffix **two** runs end with. Four characters are a
 * run's own tail and not a unique key, so the console refuses to guess: a node
 * that opened the wrong run would be worse than a node that opens nothing. */
export const GRAPH_RUN_AMBIGUOUS = 'two runs in this console’s run list end with this task’s run suffix'

/** GRAPH_RUN_OPENS is the tooltip of a node that does open a run. It is the
 * console's own sentence about what the gesture does, and it names no run id. */
export const GRAPH_RUN_OPENS = 'opens this task’s run'

/** GRAPH_PR_NO_LINK_REASON is the pull request number's own tooltip: the number
 * is drawn and no destination is offered, because no document this console reads
 * names the provider a URL would have to be built from (design §5.1 rule 2, gap
 * 7). It is the same sentence `live.ts` and `run.ts` draw, and `graph.test.ts`
 * holds the three equal. */
export const GRAPH_PR_NO_LINK_REASON =
  'this CLI does not say which provider this run’s repository is on, so the console will not build a link from it'

/** GRAPH_WINDOW_OPENS is what a window card's gesture does. The card's own title
 * states the count it carries ("7 done", "+4 more"), so the sentence has only to
 * say what pressing it reads -- one sentence for both cards, because the title is
 * what tells them apart. */
export const GRAPH_WINDOW_OPENS = 'reads the next page of this plan’s hidden work'

/** GRAPH_WINDOW_READ is the sentence of a card whose every page has been read:
 * it is still drawn -- the count and the cut are the plan's own facts -- and it
 * is no longer a control, which is a thing a reader has to be told. */
export const GRAPH_WINDOW_READ = 'every page behind this card has been read'

/** GRAPH_CANVAS_LABEL is the canvas's accessible name: the picture is not the
 * only drawing of this model, and the name says which one this is. */
export const GRAPH_CANVAS_LABEL = 'the dependency graph, drawn as boxes and edges'

/** GRAPH_LIST_LABEL is the list's own name, for the same reason. */
export const GRAPH_LIST_LABEL = 'the dependency graph, drawn as a list'

/** GRAPH_FILTER_LABEL names the stream filter's group: the four things the
 * toolbar holds are nameless buttons and a set of streams, and a set of buttons
 * a reader hears one by one needs the one name they share. */
export const GRAPH_FILTER_LABEL = 'streams'

/**
 * GRAPH_SCOPE_ALL and GRAPH_SCOPE_PLAN are the two scopes this build's control
 * offers: the coordinator's own view of the installation (`fugaro graph --json`,
 * the contract's §6.22 document, which needs no checkout at all) and the plan of
 * the **checkout** this console is on (`plan status --json`, §6.12).
 *
 * They are the console's own keys and never a document's word: a scope is which
 * read a screen holds, and the CLI's own source vocabulary (`all`, `coordinator`,
 * `local:<id>`, `orchestrator:<id>`) belongs to the wire. The values are closed
 * here because the orchestrator scopes of the plan's later tasks are a *set of
 * sources inside* the coordinator's document, and a control whose values were
 * document strings would let a document choose which read the console makes.
 */
export const GRAPH_SCOPE_ALL = 'all'
export const GRAPH_SCOPE_PLAN = 'plan'

/** GRAPH_SCOPES is the control's entries, in the order the spec gives them: All
 * first (the coordinator is the overall source of truth and the scope that always
 * works), then the checkout's own plan. The orchestrator scopes the plan's later
 * tasks add are appended after these two, which is why the order is a list and
 * not two constants in a drawing. */
export const GRAPH_SCOPES: readonly GraphScope[] = Object.freeze([GRAPH_SCOPE_ALL, GRAPH_SCOPE_PLAN])

/** GRAPH_SCOPE_ALL_LABEL and GRAPH_SCOPE_PLAN_LABEL are what the control calls
 * them: the first names which view it is (the coordinator's, so a reader who has
 * only ever seen the checkout's plan is not surprised by the whole installation),
 * and the second names the requirement its own read has. */
export const GRAPH_SCOPE_ALL_LABEL = 'All (coordinator)'
export const GRAPH_SCOPE_PLAN_LABEL = 'Plans of this checkout'

/** GRAPH_SCOPE_LABEL is the control's accessible name: a `<select>` beside three
 * buttons and a stream filter needs to say what it chooses. */
export const GRAPH_SCOPE_LABEL = 'scope'

/** GRAPH_SCOPE_EMPTY is what a coordinator scope with no node at all says. It is
 * a sentence of its own rather than the plan's `GRAPH_NO_PLANS`: a scope whose
 * sources are all down is not a checkout with no plan, and the sources' own rows
 * above this sentence are what tells the two apart. */
export const GRAPH_SCOPE_EMPTY = 'this scope answered with no node'

/** GRAPH_SOURCES_LABEL names the source list's group, for GRAPH_FILTER_LABEL's
 * reason: the rows are one fact -- which sources answered, and how -- and a
 * reader who hears them one by one needs the name they share. */
export const GRAPH_SOURCES_LABEL = 'sources'

/** GRAPH_SCOPE_CONTROL_CLASS is the scope control's class, and it is the hook the
 * entry finds the one control to wire by: the control is drawn in **both**
 * drawings, so the class is the whole of how the two know it is the same one. */
export const GRAPH_SCOPE_CONTROL_CLASS = 'graph-scope-select'

/** GraphScope is which read a drawing is of. */
export type GraphScope = typeof GRAPH_SCOPE_ALL | typeof GRAPH_SCOPE_PLAN

/** scopeOf reads a control's value back as a scope. A value this build does not
 * know -- a document's word, an orchestrator scope from a console that knew one
 * -- is the plan scope, which is the one read that needs nothing of the
 * coordinator: a control that could hand the screen a scope it cannot read would
 * be a control that empties the panel. */
export function scopeOf(value: string): GraphScope {
  return value === GRAPH_SCOPE_ALL ? GRAPH_SCOPE_ALL : GRAPH_SCOPE_PLAN
}

/** GRAPH_OPEN_RUN_LABEL is the inspector's own door to the run the selected task
 * is on -- the same door a card's second press opens, spelled out. */
export const GRAPH_OPEN_RUN_LABEL = 'Open run'

/** GRAPH_PAUSE_LABEL is the inspector's one write. Pausing a task is a control
 * the design's panel asks for and an operation this release's allow-lists do not
 * carry, so it is drawn `disabledWrite` and does nothing (design §2.11). */
export const GRAPH_PAUSE_LABEL = 'Pause task'

/** GRAPH_INSPECTOR_LABEL is the panel's accessible name: it is an `aside` beside
 * the canvas and nothing else on the screen says which task it is about. */
export const GRAPH_INSPECTOR_LABEL = 'the selected task'

/** GRAPH_STREAM_FACT, GRAPH_RUN_FACT, GRAPH_DEPENDS_ON and GRAPH_UNBLOCKS are
 * the four facts the panel lists, in the console's own words. */
export const GRAPH_STREAM_FACT = 'stream'
export const GRAPH_RUN_FACT = 'run'
export const GRAPH_DEPENDS_ON = 'depends on'
export const GRAPH_UNBLOCKS = 'unblocks'

/** GRAPH_INSPECTOR_NONE is what one of those two lists says when it is empty: a
 * heading with nothing under it is a reader wondering whether the panel failed to
 * draw. */
export const GRAPH_INSPECTOR_NONE = 'none'

/** GRAPH_LEGEND_TITLE is the legend's heading, and GRAPH_CRITICAL_PATH is the
 * second kind of line it names: the first is `GRAPH_DEPENDS_ON`, the word the
 * panel's own fact carries. */
export const GRAPH_LEGEND_TITLE = 'legend'
export const GRAPH_CRITICAL_PATH = 'critical path'

/**
 * GRAPH_LEGEND_WORDS is every state a card can carry, in the model's own order.
 *
 * **`stuck` is left out, and that is the one exclusion.** It is a word of the
 * model's list (`STATE_WORDS`) that no reading reaches -- `plan status` writes it
 * for no state this console draws -- and a legend line for a word no card ever
 * spells is a line about nothing.
 */
export const GRAPH_LEGEND_WORDS: readonly StateWord[] = Object.freeze(
  STATE_WORDS.filter((word) => word !== 'stuck'),
)

/**
 * GRAPH_NODE_TITLE_LINE_CODE_POINTS is how much of a node's title one **line of a
 * card** holds, and GRAPH_NODE_TITLE_LINES is how many lines a card draws.
 *
 * GV2.3a already cut the sentence at 200 code points for the model; a card is
 * `GRAPH_NODE_WIDTH` wide and its title is drawn as lines rather than as one run,
 * because SVG text neither wraps nor clips and a longer title would draw outside
 * its box. The lines are filled by whole words (a word too long for one line is
 * broken at the bound, which is the only place a line is cut mid-word), and the
 * card cuts -- with the cut marked -- **only when the title does not fit the
 * lines it has**. The whole title is drawn in the list view: a card is a card,
 * and the list is where a reader goes for the whole sentence.
 */
export const GRAPH_NODE_TITLE_LINE_CODE_POINTS = 30
export const GRAPH_NODE_TITLE_LINES = 3

/** GRAPH_ZOOM_STEP is what one zoom gesture multiplies the zoom by -- a pinch
 * and a Ctrl-scroll are one event in a browser (`ctrlKey`, `wheelViewGesture`),
 * so one step serves both. GRAPH_ZOOM_MIN/GRAPH_ZOOM_MAX bound the result: a
 * graph zoomed past either end is a graph a person cannot find their way back
 * from with one gesture. */
export const GRAPH_ZOOM_STEP = 1.25
export const GRAPH_ZOOM_MIN = 0.5
export const GRAPH_ZOOM_MAX = 8

/**
 * GRAPH_MIN_SCALE is the scale a card stays **readable** at, as the fraction of
 * a card's own width: at 0.75 a card -- `GRAPH_NODE_WIDTH`, 260 px -- is 195 px
 * wide, and the title inside it (the theme's `--text-sm`, 13 px) is drawn at
 * 9.75 px, its footnotes (`--text-xs`, 12 px) at 9 px. Drawn under it, a card's
 * title wraps over three lines and is read as a grey block rather than words --
 * the reading a picture too wide for its panel used to be forced into, because
 * fitting the width alone shrinks a wide picture until nothing in it can be read
 * (D735).
 *
 * **It is a floor the picture is drawn at, and not a size the canvas is held
 * at** (D2900). The canvas is drawn at the pane's own width, and a window
 * narrower than the console opens in draws the picture under this scale rather
 * than scrolling it across.
 */
export const GRAPH_MIN_SCALE = 0.75

/**
 * GRAPH_REFRESH_MS is how often the plan is re-read while the graph is on screen:
 * 60,000 ms, which is **the cadence GV2.1 gave this read** -- `cli.ts`'s
 * `PLAN_STATUS_MIN_INTERVAL_MS` is how long `plan.status` serves the document it
 * already read, and re-reading it more often than that would ask for a document
 * the source is going to hand back anyway. A second copy of the number rather
 * than an import, for the reason `live.ts`'s `LIVE_STALE_AFTER_SECONDS` is one:
 * the renderer does not reach into the main process's source module (which holds
 * the child-process machinery), and `graph.test.ts` holds the two equal so the
 * copies cannot drift.
 *
 * The **feed** is a different read and keeps its own cadence (`LIVE_POLL_MS` in
 * the entry): a stage is the thing that moves, and the plan is the thing that
 * does not.
 */
export const GRAPH_REFRESH_MS = 60_000

/** GRAPH_PAD is the room between a release box and the tasks in it, and between
 * the picture's own edge and the outermost box. */
export const GRAPH_PAD = 18

/** GRAPH_RELEASE_HEAD is the room a release box keeps above its tasks for the
 * two lines of its own heading: the name line, and the "n of m done" bar. The
 * layout engine places the tasks and nothing else, so the box is grown upward
 * for its head rather than drawn over the first row of cards. */
export const GRAPH_RELEASE_HEAD = 30

/** GRAPH_BAND_LABEL_LINE is the room a stream band's own label takes above the
 * release box under it, and GRAPH_BAND_HEAD is the whole head a band draws above
 * its topmost card: the line, and the room the label needs over the release
 * heading (GRAPH_RELEASE_HEAD), because both are drawn at the left of the same
 * region and the label is the outer of the two. */
export const GRAPH_BAND_LABEL_LINE = 22
export const GRAPH_BAND_HEAD = GRAPH_RELEASE_HEAD + GRAPH_BAND_LABEL_LINE

/** GRAPH_LAYER_GAP is the room this screen asks the layout engine to leave
 * between two cards: the head room a band and a release box draw above their
 * tasks (GRAPH_BAND_HEAD) and the padding they keep around them (GRAPH_PAD
 * twice). The engine's own room is 20 px, which is less than one heading needs:
 * a box grown upward for its heading -- and the band above it grown for its
 * label -- then reaches over the card drawn above it, and a card is drawn after
 * every box and paints over it. */
export const GRAPH_LAYER_GAP = GRAPH_PAD * 2 + GRAPH_BAND_HEAD

/** GRAPH_LAYER_OPTION, GRAPH_NODE_OPTION and GRAPH_COMPONENT_OPTION are the three
 * ELK settings GRAPH_LAYER_GAP is passed as: the room between two layers, the
 * room between two cards **of one layer**, and the room between two components.
 *
 * **The middle one is this direction's own.** With the picture's depth running
 * left to right, two tasks of one layer sit one above the other and the room
 * between them is the vertical one an engine calls `elk.spacing.nodeNode` --
 * which is where a release box's heading and a stream band's label are drawn.
 * They are named here rather than written inline because they are strings ELK
 * parses, so the layout test reads the same spellings the screen sends. */
export const GRAPH_LAYER_OPTION = 'elk.layered.spacing.nodeNodeBetweenLayers'
export const GRAPH_NODE_OPTION = 'elk.spacing.nodeNode'

/** GRAPH_COMPONENT_OPTION is the ELK setting GRAPH_LAYER_GAP is passed as for
 * the room between two components -- tasks no edge joins. It carries the same
 * room as GRAPH_LAYER_OPTION because a heading does not know which of the two it
 * is under: the engine's own 20 px is less than one heading needs, and a task
 * that waits on nothing is a component of its own, so an isolated task's card
 * would cover the next release's heading exactly as a row above it would. */
export const GRAPH_COMPONENT_OPTION = 'elk.spacing.componentComponent'

/** GRAPH_WORD_SLOT, GRAPH_CRITICAL_SLOT, GRAPH_PR_SLOT, GRAPH_RUN_SLOT and
 * GRAPH_MARK_SLOT are the x offsets of the cells along a card of
 * `GRAPH_NODE_WIDTH`. They are fixed slots rather than measured ones: SVG text
 * has no width a screen can read, and a slot is a place a reader's eye learns. */
const GRAPH_WORD_SLOT = 12
const GRAPH_CRITICAL_SLOT = 104
const GRAPH_PR_SLOT = 12
const GRAPH_RUN_SLOT = 46
const GRAPH_MARK_SLOT = 112

/** GRAPH_TITLE_LINE_Y and GRAPH_TITLE_LINE_HEIGHT are where a card's title
 * starts and how far apart its lines sit, and GRAPH_WORD_LINE_Y and
 * GRAPH_META_LINE_Y are the two lines under them: the state's own word, then the
 * pull request, the run and the reading's mark. They are the card's own
 * geometry -- `GRAPH_NODE_HEIGHT` is what they add up to -- and they are the
 * baseline of each line, which is what SVG writes. */
const GRAPH_TITLE_LINE_Y = 18
const GRAPH_TITLE_LINE_HEIGHT = 15
const GRAPH_WORD_LINE_Y = 64
const GRAPH_META_LINE_Y = 78

/** GRAPH_RUNNING_WORDS are the four words a task being worked on draws first, and
 * they are the four the comet's own rule selects. Three are the stages a person
 * watches; the fourth is `queued`, which `primaryWord` produces for a run whose
 * stage this screen has no word for -- `plan`, `bootstrap`, `check`, `finalize`,
 * `render`, `writeback` or none at all. `queued` is only ever a *running* task
 * ("live, and not in a stage a person watches"), so leaving it out would leave a
 * task that is genuinely running with no motion at all (design section 3.9's
 * amendment, and the spec's "extend for other known states"). */
const GRAPH_RUNNING_WORDS: readonly StateWord[] = Object.freeze(['implementing', 'in review', 'fixing', 'queued'])

/** GRAPH_NODE_RX is the card's own corner radius, written on the box and again on
 * the streak that travels it: the two have to be the same arc, or the streak
 * leaves the border at every corner. */
const GRAPH_NODE_RX = 6

/** GRAPH_NODE_RADIUS is that radius as the attribute it is written as. */
const GRAPH_NODE_RADIUS = String(GRAPH_NODE_RX)

/** GRAPH_GLOW_OFFSET is how far the glow behind a critical card reaches past its
 * own boundary: enough that the card's fill hides the middle of the glow and only
 * the spill around it shows. */
const GRAPH_GLOW_OFFSET = 6

/** GRAPH_GLOW_RADIUS is the card's radius plus that offset. Two arcs with one
 * centre keep the glow the same distance out at the corners as along the edges; a
 * glow drawn with the card's own radius would pinch shut where they meet. */
const GRAPH_GLOW_RADIUS = String(GRAPH_NODE_RX + GRAPH_GLOW_OFFSET)

// ---------------------------------------------------------------------------
// The state a person chose
// ---------------------------------------------------------------------------

/**
 * GraphState is everything about the screen that is not the document: which tab
 * is chosen, which of the two drawings is up, which node is selected, which
 * finished-release chips are open, and where the canvas is looking (its pan and
 * its zoom).
 *
 * It is the screen's own and it is **not** part of the layout's key: a selection,
 * an open chip or a zoom must not re-lay anything out, and GV2.3a's
 * `structureHash` cannot see any of these -- which is what makes "a watch frame
 * that changes nothing structural does not re-lay-out" true of the state as well
 * as of the document.
 *
 * `selected` is a node's **layout key** (`nodeKey`) and `expanded` holds release
 * keys: both are qualified by the plan, because two plans of one checkout may
 * hold the same task id or the same version.
 */
export interface GraphState {
  readonly tab: GraphTab
  readonly view: GraphViewName
  readonly selected: string | null
  readonly expanded: readonly string[]
  readonly zoom: number
  /** `pan` is how far the view is moved across the picture, kept beside the
   * zoom so a redraw paints the view a gesture left rather than recentring the
   * picture: neither is in the layout's key, so a pan or a zoom re-lays nothing
   * out. */
  readonly pan: GraphPan
  /** `move` is the confirmation a drag, a drop or the row's own button put up
   * (GV3.2), or `null` while no move is in hand. It is the screen's own state
   * like the other five -- the sheet is part of the drawing and not a window of
   * its own, so it is redrawn with everything else and a state change cannot
   * draw one scope's sheet over the other's -- and it is deliberately **not**
   * part of the layout's key: a sheet changes no structure. */
  readonly move: MoveSheet | null
  /** `scope` is which read is drawn (CG10). It is the screen's own state like
   * the other five, and a drawing is a function of it: the coordinator scope has
   * no positions, no canvas and no legend, and the plan scope has no source
   * rows. */
  readonly scope: GraphScope
}

/** GRAPH_NO_PAN is the view with the picture in the frame. */
export const GRAPH_NO_PAN: GraphPan = Object.freeze({ x: 0, y: 0 })

/** GRAPH_INITIAL_STATE is the screen as it opens: every stream at once (the
 * canvas), nothing selected, no chip open, the whole picture in the frame, and
 * the **plan** scope -- the checkout this console is on is the read it can make
 * without a coordinator, and `loadScope` is what puts a coordinator read up. */
export const GRAPH_INITIAL_STATE: GraphState = Object.freeze({
  tab: null,
  view: 'graph',
  selected: null,
  expanded: Object.freeze([]),
  zoom: 1,
  pan: GRAPH_NO_PAN,
  move: null,
  scope: GRAPH_SCOPE_PLAN,
})

/** GraphPicture is one drawing's inputs: the model, the positions the engine
 * answered with (or `null` while it has not), the state, the console's run list
 * -- which is what a node's door is resolved against -- and the sentence a
 * refused scope is answered with, which is a fact about the **read** and so is
 * drawn in the drawing rather than on a screen of its own (T3). */
export interface GraphPicture {
  readonly model: GraphModel
  readonly positions: Positions | null
  readonly state: GraphState
  readonly runs: readonly string[]
  readonly notice: string | null
}

/** ScopePicture is the coordinator drawing's inputs: the scope's own model, the
 * same state, and the same notice. It carries positions' counterpart by carrying
 * **no positions at all**: nothing in this scope is laid out, so there is nothing
 * for the engine to answer and nothing that can fail -- which is also why it
 * carries no run list, since a coordinator node names no run of this console's
 * own and a door would open nothing.
 *
 * The record's dependencies are drawn **as words beside a task** and not as lines
 * between two cards (GV4.1): a marker names the stream and the box the needed
 * task is in, which is what a reader can still act on when the tab they are
 * looking at is the one stream the other task is not in. That is why the scope
 * needs no positions even now that its document carries edges -- the picture is
 * still a reading. */
export interface ScopePicture {
  readonly model: ScopeModel
  readonly state: GraphState
  readonly notice: string | null
}

// ---------------------------------------------------------------------------
// The two joins: the live stage, and a node's run
// ---------------------------------------------------------------------------

/** releaseKey is a release as this screen's own identity for it: the plan's id
 * and the version, qualified by the plan's length so no id can forge a boundary
 * from the inside -- the same rule `layout.ts`'s keys keep. */
export function releaseKey(plan: string, version: string): string {
  return `${String(plan.length)}:${plan}:${version}`
}

/**
 * runIdsIn is the console's current run list: every run id a `runs ls --json`
 * document names.
 *
 * **`rigorIndex` is not this, and that is why the reader is here.** That index is
 * keyed by run id too, but it drops every row whose rigor block it cannot show --
 * a run from before the field, or one that died before bootstrap -- and a run
 * missing from the list would make this screen answer "no run ends with that
 * suffix" about a run the CLI did print. The pair of keys read here is the same
 * pair (`run`, or the older `run_id`), in the same order.
 */
export function runIdsIn(document: unknown): readonly string[] {
  const record = objectAt(document)
  const rows = record === null ? undefined : record['runs']
  if (!Array.isArray(rows)) return Object.freeze([])
  const ids: string[] = []
  for (const row of rows) {
    const entry = objectAt(row)
    if (entry === null) continue
    const id = textAt(entry['run']) ?? textAt(entry['run_id'])
    if (id === null || id === '') continue
    if (!ids.includes(id)) ids.push(id)
  }
  return Object.freeze(ids)
}

/** runForSuffix is which run a node's four-character suffix names: the one run
 * in `runs` that ends with it, or `null` when none does and when more than one
 * does. */
export function runForSuffix(suffix: string, runs: readonly string[]): string | null {
  const matches = matchesFor(suffix, runs)
  return matches.length === 1 ? (matches[0] as string) : null
}

function matchesFor(suffix: string, runs: readonly string[]): readonly string[] {
  if (suffix === '') return []
  // A run whose whole id is the suffix is not a run the suffix names: the
  // suffix is a run id's *tail*, and `plan status` writes four characters of a
  // much longer id.
  return runs.filter((run) => run.length > suffix.length && run.endsWith(suffix))
}

/** RunDoor is what a node's gesture is worth, and what it says when it is worth
 * nothing: the run id it opens, or the console's sentence about why it opens
 * none. */
export interface RunDoor {
  readonly run: string | null
  readonly because: string
}

/** doorFor is the suffix join with the sentence a reader is owed. A node with no
 * run at all is `GRAPH_NO_RUN`; a suffix no run ends with is
 * `GRAPH_NO_RUN_LISTED`; a suffix two runs end with is `GRAPH_RUN_AMBIGUOUS` and
 * is never resolved to one of them.
 *
 * **A window card's door is its page and not a run** (GW3): the plan's "N done"
 * and "+N more" cards are not tasks (`graph/model.ts`'s `GraphNode.page`), so the
 * suffix join has nothing to read, and what the card's gesture is worth is the
 * next page behind it -- `GRAPH_WINDOW_OPENS` while one is left and
 * `GRAPH_WINDOW_READ` once there is none. Both are this file's own sentences, and
 * a card never carries a run id. */
export function doorFor(node: GraphNode, runs: readonly string[]): RunDoor {
  if (node.page !== null) {
    return { run: null, because: node.expand === null ? GRAPH_WINDOW_READ : GRAPH_WINDOW_OPENS }
  }
  const suffix = node.run.ok ? node.run.text : ''
  if (suffix === '') return { run: null, because: GRAPH_NO_RUN }
  const matches = matchesFor(suffix, runs)
  if (matches.length === 0) return { run: null, because: GRAPH_NO_RUN_LISTED }
  if (matches.length > 1) return { run: null, because: GRAPH_RUN_AMBIGUOUS }
  return { run: matches[0] as string, because: GRAPH_RUN_OPENS }
}

/**
 * withFeedStages is the plan document with the **live stages** the feed knows
 * folded in: a node whose run this frame is running, joined by the run suffix,
 * takes the frame's stage.
 *
 * Three rules, and each one is a way of *not* guessing:
 *
 *   - **Only a `running` node takes a stage.** The words read a stage only for a
 *     running task (`stateWords`), so a stage written onto a finished one would
 *     change nothing on the screen and everything in the model;
 *   - **Only an unambiguous suffix**, exactly as a node's door is resolved;
 *   - **Only a non-empty stage.** A frame that has not reached a stage yet
 *     carries none, and an empty stage is not `queued` -- it is "no reading", and
 *     the plan's own stage stands.
 *
 * The document's `state` is never taken from the feed. A `RunView` is a watch row
 * and not `plan.StateNode.State`: this console would have to invent the mapping
 * from `queued`/`halted` flags to one of the CLI's six states, and the whole
 * point of `schema.ts`'s `PlanState` being closed is that a word this build does
 * not know is a refusal rather than a guess.
 */
export function withFeedStages(document: PlanStatusView, feed: readonly RunView[]): PlanStatusView {
  const stages = feedStages(feed)
  if (stages.size === 0) return document
  let changed = false
  const plans = document.plans.map((plan) => {
    let planChanged = false
    const nodes = plan.nodes.map((node) => {
      const stage = stageFor(node, stages)
      if (stage === null) return node
      planChanged = true
      return { ...node, stage }
    })
    if (!planChanged) return plan
    changed = true
    return { ...plan, nodes }
  })
  return changed ? { ...document, plans } : document
}

/** feedStages is the frame's own suffix index: the stage one suffix names, with
 * every suffix two rows give different answers about removed -- so a lookup can
 * only answer a stage the frame is unambiguous about.
 *
 * The suffix is a run's **short id** (`shared/shortid.ts`'s `shortRun`, the one
 * rule this console and the CLI share), which is the same four characters this
 * index held when it spelled the cut out itself: a frame row's run is a whole id
 * (`20261025-121805-d204`), and the four the plan's node carries are its end. */
function feedStages(feed: readonly RunView[]): ReadonlyMap<string, string> {
  const seen = new Map<string, string | null>()
  for (const row of feed) {
    if (row.run.length <= MIN_ENDING) continue
    const suffix = shortRun(row.run)
    const stage = row.stage === '' ? null : row.stage
    const known = seen.get(suffix)
    if (known === undefined) seen.set(suffix, stage)
    else if (known !== stage) seen.set(suffix, null)
  }
  const stages = new Map<string, string>()
  for (const [suffix, stage] of seen) if (stage !== null) stages.set(suffix, stage)
  return stages
}

/** drawnStages is what a frame says about **the graph this screen draws**: the
 * `run=stage` pairs of the tasks that are running and that this frame has a stage
 * for, sorted so two frames that say the same thing about the same tasks have the
 * same key however the rows were ordered.
 *
 * **The feed's other rows are deliberately not in the key.** A `live.watch` frame
 * is installation-wide -- it carries every run the console can see, another
 * checkout's included -- and a key that took all of it would rebuild the graph
 * (re-running `buildGraphModel` over every node, and `renderGraph` over the whole
 * DOM) for a picture that did not change, on a poll that runs every second. The
 * key is therefore a function of the *fold* and not of the frame: an unchanged
 * key means `withFeedStages` would return the same document, so the model, the
 * positions and the drawing are the ones already on screen.
 *
 * A stage a plan the current tab hides would take is still in the key. The tab
 * drops whole plans and the caps drop tasks, so this is a superset of what the
 * drawing folds in: the cost of a hidden task's stage moving is one redraw, where
 * leaving it out could leave a drawn word stale. */
function drawnStages(document: PlanStatusView, feed: readonly RunView[]): string {
  const stages = feedStages(feed)
  if (stages.size === 0) return ''
  const pairs: string[] = []
  for (const plan of document.plans) {
    for (const node of plan.nodes) {
      const stage = stageFor(node, stages)
      if (stage !== null) pairs.push(`${node.run}=${stage}`)
    }
  }
  return pairs.sort().join(',')
}

function stageFor(node: PlanNodeView, stages: ReadonlyMap<string, string>): string | null {
  if (node.state !== 'running' || node.run === '') return null
  const stage = stages.get(node.run)
  return stage === undefined ? null : stage
}

function objectAt(raw: unknown): Record<string, unknown> | null {
  if (raw === null || typeof raw !== 'object' || Array.isArray(raw)) return null
  return raw as Record<string, unknown>
}

function textAt(raw: unknown): string | null {
  return typeof raw === 'string' ? raw : null
}

// ---------------------------------------------------------------------------
// The drawing's own helpers
// ---------------------------------------------------------------------------

/** elementIn stamps the classes one element carries. It is the one place a class
 * list is joined, so the scan's vocabulary has one entry for the join rather
 * than one per helper. */
function elementIn(element: ScreenElement, classes: readonly string[]): ScreenElement {
  element.setAttribute('class', classes.join(' '))
  return element
}

/** make is a fresh element of the console's own making, in the HTML namespace. */
function make(factory: ScreenFactory, tag: string, ...classes: string[]): ScreenElement {
  return elementIn(factory.create(tag), classes)
}

/** makeNS is `make` in the SVG namespace. */
function makeNS(factory: GraphFactory, tag: string, ...classes: string[]): ScreenElement {
  return elementIn(factory.createNS(tag), classes)
}

/** literal writes the console's own vocabulary -- never a document's string,
 * which comes through `drawInto` below. It is the file's only text-slot writer. */
function literal(element: ScreenElement, text: string): ScreenElement {
  element.textContent = text
  return element
}

/** cell is a text cell of the console's own making, appended to a parent. */
function cell(parent: ScreenElement, factory: ScreenFactory, tag: string, ...classes: string[]): ScreenElement {
  const element = make(factory, tag, ...classes)
  parent.append(element)
  return element
}

/** cellNS is `cell` in the SVG namespace. */
function cellNS(parent: ScreenElement, factory: GraphFactory, tag: string, ...classes: string[]): ScreenElement {
  const element = makeNS(factory, tag, ...classes)
  parent.append(element)
  return element
}

/**
 * drawInto writes one `Sanitized` value into an element this factory made: the
 * text the sanitizer drew, or the console's `n/a` with the reason in the
 * `title`.
 *
 * This is `putText`'s own pair of outcomes, and it is here rather than in
 * `putText` because the value has **already** been through `sanitizeText` -- the
 * model did it, with each field's own class and wire path -- and `sanitizeText`
 * refuses anything that is not a string, so handing it a `Sanitized` value would
 * draw `n/a` with "the value is a object, not text" beside every field on this
 * screen. The reasoning is the one `version.ts`'s `versionText` keeps: a drawer
 * may write a sanitizer's own answer, and it may write nothing else.
 */
function drawInto(element: ScreenElement, value: Sanitized): ScreenElement {
  if (value.ok) return literal(element, value.text)
  literal(element, UNAVAILABLE_MARK)
  element.setAttribute('title', value.reason)
  return element
}

/** drawn is `drawInto` on a fresh cell. */
function drawn(parent: ScreenElement, factory: ScreenFactory, tag: string, value: Sanitized, ...classes: string[]): ScreenElement {
  return drawInto(cell(parent, factory, tag, ...classes), value)
}

/** drawnNS is `drawn` in the SVG namespace. */
function drawnNS(parent: ScreenElement, factory: GraphFactory, tag: string, value: Sanitized, ...classes: string[]): ScreenElement {
  return drawInto(cellNS(parent, factory, tag, ...classes), value)
}

/** markWord is a state word as a cell of its own, carrying the word it draws in
 * `data-word` -- the hook a rule may colour, and the text a reader who sees no
 * colour reads. */
function markWord(element: ScreenElement, word: string): ScreenElement {
  element.setAttribute('data-word', word)
  return literal(element, word)
}

/** words is a node's words as one cell, each word its own element. */
function words(parent: ScreenElement, factory: ScreenFactory, node: GraphNode): ScreenElement {
  const element = cell(parent, factory, 'span', 'graph-words')
  for (const word of node.words) markWord(cell(element, factory, 'span', 'graph-word'), word)
  return element
}

/** wordsNS is `words` in the SVG namespace: each word its own `text` element, at
 * the slot its position in the list gives it. */
function wordsNS(parent: ScreenElement, factory: GraphFactory, node: GraphNode): void {
  for (const [index, word] of node.words.entries()) {
    const element = cellNS(parent, factory, 'text', 'graph-node-word')
    geometry(element, 'x', index === 0 ? GRAPH_WORD_SLOT : GRAPH_CRITICAL_SLOT)
    geometry(element, 'y', GRAPH_WORD_LINE_Y)
    markWord(element, word)
  }
}

/** tooltip is the sentence an element's gesture is owed, as SVG's own tooltip
 * (`<title>`, the element a browser shows on hover) -- which is why the reason is
 * an element here and a `title` attribute where an HTML cell carries one: this
 * element is inside an `<svg>`, and an SVG element's tooltip is its child. */
function tooltip(factory: GraphFactory, reason: string): ScreenElement {
  return literal(makeNS(factory, 'title'), reason)
}

/** coord writes one coordinate. Every number that reaches SVG geometry goes
 * through here, so a reply the layout client let through as a finite number is
 * the only kind of value that can be spelled into an attribute. */
function coord(value: number): string {
  return String(value)
}

/** geometry writes one SVG geometry attribute. Every coordinate this screen
 * draws reaches the document through here, so the scan's vocabulary has one
 * entry for all of them rather than one per attribute name. */
function geometry(element: ScreenElement, name: string, value: number): ScreenElement {
  element.setAttribute(name, coord(value))
  return element
}

/** shift places a group at a point: a card's own coordinates are its box's, and
 * the group carries the engine's answer as a translation. */
function shift(element: ScreenElement, x: number, y: number): ScreenElement {
  element.setAttribute('transform', `translate(${coord(x)} ${coord(y)})`)
  return element
}

/**
 * titleLines is the title as the lines a card holds: the model's cut, wrapped
 * over the card's own lines, and cut again -- with the cut marked -- only when
 * the wrap does not fit them.
 *
 * **The wrap breaks between words**, because a line broken inside a word is a
 * word a reader has to reassemble, which is the thing an ellipsis was already
 * accused of. A single word longer than a whole line is the one case a line is
 * cut mid-word, and it is broken rather than dropped.
 *
 * `[...text]` iterates code points, so a surrogate pair is never split into the
 * two lone halves a font draws as a box -- neither by the wrap nor by the cut.
 */
function titleLines(value: Sanitized): readonly string[] {
  if (!value.ok) return [UNAVAILABLE_MARK]
  const lines: string[] = []
  for (const word of wrapWords(value.text)) {
    const at = lines.length - 1
    const line = lines[at] ?? ''
    if (line !== '' && [...line].length + 1 + [...word].length <= GRAPH_NODE_TITLE_LINE_CODE_POINTS) {
      lines[at] = `${line} ${word}`
      continue
    }
    if ([...word].length <= GRAPH_NODE_TITLE_LINE_CODE_POINTS) {
      lines.push(word)
      continue
    }
    // One word longer than a line: it fills as many lines as it needs, so the
    // rest of the title is not lost behind it.
    const points = [...word]
    for (let at = 0; at < points.length; at += GRAPH_NODE_TITLE_LINE_CODE_POINTS) {
      lines.push(points.slice(at, at + GRAPH_NODE_TITLE_LINE_CODE_POINTS).join(''))
    }
  }
  if (lines.length <= GRAPH_NODE_TITLE_LINES) return lines
  const held = lines.slice(0, GRAPH_NODE_TITLE_LINES)
  const last = [...(held[GRAPH_NODE_TITLE_LINES - 1] ?? '')]
  held[GRAPH_NODE_TITLE_LINES - 1] = `${last.slice(0, GRAPH_NODE_TITLE_LINE_CODE_POINTS - 1).join('')}…`
  return held
}

/** wrapWords is a title's words, with every run of whitespace between two of them
 * read as the one space a line break takes: the wrap puts the words back with a
 * space of its own, so a tab or a run of spaces in a title is drawn as one. */
function wrapWords(text: string): readonly string[] {
  return text.split(/\s+/).filter((word) => word !== '')
}

/** barText is a release's "n of m done" as one text run. The two figures go
 * through `formatReading`, the console's only formatter, so a release whose
 * counters the document does not carry reads `n/a` and never `0 of 0`. */
function barText(release: GraphRelease): string {
  return `${formatReading(release.done, 'count')} of ${formatReading(release.total, 'count')} done`
}

/** notShownNote is the note a bound's drop is drawn as: the count, then the
 * console's own words, singular or plural. */
function notShownNote(count: number): string {
  return `${String(count)} ${count === 1 ? GRAPH_NOT_SHOWN_SINGULAR : GRAPH_NOT_SHOWN_PLURAL}`
}

interface Rect {
  readonly x: number
  readonly y: number
  readonly width: number
  readonly height: number
}

/** boxOf is the rectangle a release's tasks occupy, padded, with the head its
 * own heading needs. The layout is **flat** -- GV2.2's client is given nodes and
 * edges and no containers -- so a release is drawn as the box around the tasks in
 * it, which is the release's own answer to "where am I" and needs no second
 * layout. A release with no task on the picture has no box: there is nothing to
 * draw one around, and the chips and the list still name it. */
function boxOf(rects: readonly Rect[]): Rect | null {
  if (rects.length === 0) return null
  const left = Math.min(...rects.map((rect) => rect.x))
  const top = Math.min(...rects.map((rect) => rect.y))
  const right = Math.max(...rects.map((rect) => rect.x + rect.width))
  const bottom = Math.max(...rects.map((rect) => rect.y + rect.height))
  return {
    x: left - GRAPH_PAD,
    y: top - GRAPH_PAD - GRAPH_RELEASE_HEAD,
    width: right - left + GRAPH_PAD * 2,
    height: bottom - top + GRAPH_PAD * 2 + GRAPH_RELEASE_HEAD,
  }
}

/** place writes a rectangle's four geometry attributes. */
function place(element: ScreenElement, rect: Rect): void {
  geometry(element, 'x', rect.x)
  geometry(element, 'y', rect.y)
  geometry(element, 'width', rect.width)
  geometry(element, 'height', rect.height)
}

/** pathOf is a routed edge as one SVG path: one `M`/`L` run per section, and the
 * engine's own bend points in between. */
function pathOf(sections: readonly RouteSection[]): string {
  return sections
    .map((section) => {
      const bends = (section.bendPoints ?? []).map((point) => `L ${coord(point.x)} ${coord(point.y)}`)
      const start = `M ${coord(section.startPoint.x)} ${coord(section.startPoint.y)}`
      const end = `L ${coord(section.endPoint.x)} ${coord(section.endPoint.y)}`
      return [start, ...bends, end].join(' ')
    })
    .join(' ')
}

/** contentBounds is the whole picture's rectangle, or null when nothing was
 * placed -- the layout the worker did not answer, or a graph with no node.
 *
 * `extra` is what the picture draws that no node's rectangle holds: the stream
 * bands, whose heads stand above the tasks in them. A picture framed on the
 * nodes alone would crop every band's label. */
function contentBounds(model: GraphModel, placed: ReadonlyMap<string, Rect>, extra: readonly Rect[] = []): Rect | null {
  const rects: Rect[] = [...extra]
  for (const column of model.columns) {
    for (const plan of column.plans) {
      for (const node of plan.nodes) {
        const rect = placed.get(nodeKey(plan.id, node.id))
        if (rect !== undefined) rects.push(rect)
      }
    }
  }
  return boxOf(rects)
}

/** StreamBand is one stream's band: the stream it is drawn for, what the model
 * calls it, and the rectangle it covers. */
interface StreamBand {
  readonly stream: string
  readonly label: Sanitized
  readonly rect: Rect
}

/** bandOf is the rectangle a band covers: the stream's own tasks, padded, with
 * the head its label needs above them. A stream with no task on the picture has
 * no band, because there is nothing to draw one around. */
function bandOf(rects: readonly Rect[]): Rect | null {
  if (rects.length === 0) return null
  const left = Math.min(...rects.map((rect) => rect.x))
  const top = Math.min(...rects.map((rect) => rect.y))
  const right = Math.max(...rects.map((rect) => rect.x + rect.width))
  const bottom = Math.max(...rects.map((rect) => rect.y + rect.height))
  return {
    x: left - GRAPH_PAD,
    y: top - GRAPH_PAD - GRAPH_BAND_HEAD,
    width: right - left + GRAPH_PAD * 2,
    height: bottom - top + GRAPH_PAD * 2 + GRAPH_BAND_HEAD,
  }
}

/**
 * streamBands is the bands the canvas draws: one per stream of the model, in the
 * model's own order, over the tasks **the canvas draws** -- a band around the
 * tasks a shut chip hides would be a band around empty space.
 *
 * The band is the model's stream grouping made geometry: each stream is laid out
 * on a run of its own and the runs are stacked as rows (`layout.ts`), so the row
 * a stream's tasks occupy is that run's own rectangle around them, drawn behind
 * everything else -- and a band is therefore exactly a row, which is what keeps
 * one stream's band off another stream's cards.
 */
function streamBands(picture: GraphPicture, placed: ReadonlyMap<string, Rect>): readonly StreamBand[] {
  const bands: StreamBand[] = []
  for (const column of picture.model.columns) {
    const rects: Rect[] = []
    for (const plan of column.plans) {
      const shown = visibleNodes(picture, plan)
      for (const node of plan.nodes) {
        const key = nodeKey(plan.id, node.id)
        if (!shown.has(key)) continue
        const rect = placed.get(key)
        if (rect !== undefined) rects.push(rect)
      }
    }
    const rect = bandOf(rects)
    if (rect === null) continue
    bands.push({ stream: column.stream, label: column.label, rect })
  }
  return bands
}

/** band is one stream's band: the ground its tasks sit on, and the stream's own
 * name at the band's head. The name is the model's sanitized label like every
 * other document string, and the console's own words for the plans that name no
 * stream ("no stream"). */
function band(factory: GraphFactory, one: StreamBand): ScreenElement {
  const group = makeNS(factory, 'g', 'graph-band')
  group.setAttribute('data-stream', one.stream)
  const outline = makeNS(factory, 'rect', 'graph-band-box')
  place(outline, one.rect)
  group.append(outline)
  const label = drawnNS(group, factory, 'text', one.label, 'graph-band-label')
  geometry(label, 'x', one.rect.x + 8)
  geometry(label, 'y', one.rect.y + 15)
  return group
}

/** GraphPan is how far the view is moved from the picture's own centre, in the
 * picture's own units. It is the half of the view a zoom does not name: zoom is
 * a scale, and a pan is a place, and a redraw paints the view from both. */
export interface GraphPan {
  readonly x: number
  readonly y: number
}

/**
 * viewBoxOf is what the canvas is looking at: the whole picture scaled by the
 * zoom around the picture's own centre, then moved by the pan, so a zoom step
 * keeps what a person is looking at in the middle of the frame and a pan carries
 * the view across the picture.
 *
 * `viewBox` is an attribute of the `<svg>` element, which is why zoom, pinch and
 * fit are three ways of writing one string and not three transforms: nothing
 * here needs a style. `clampZoom` bounds it, because a graph zoomed past either
 * end is a graph a person cannot find their way back from with one gesture.
 */
export function viewBoxOf(bounds: Rect, zoom: number, pan: GraphPan = GRAPH_NO_PAN): string {
  const scale = clampZoom(zoom)
  const width = bounds.width / scale
  const height = bounds.height / scale
  const x = bounds.x + (bounds.width - width) / 2 + pan.x
  const y = bounds.y + (bounds.height - height) / 2 + pan.y
  return `${coord(x)} ${coord(y)} ${coord(width)} ${coord(height)}`
}

/**
 * clampZoom is the one bound on the zoom, and it is applied **where the zoom is
 * stored** and not only where it is drawn.
 *
 * `viewBoxOf` clamps the number it is handed, which keeps the picture drawable;
 * `moveView` computes each zoom step from the frame and the view on the element
 * (`zoom * step`), and the entry stores the clamped number it hands back, so a
 * screen that *kept* an unbounded number would need a hundred scrolls to come
 * back from one pinch, and each of them would draw the same clamped viewBox --
 * a control that looks stuck. Storing the bound is what makes the next step a
 * step from the edge.
 */
export function clampZoom(zoom: number): number {
  return Math.min(GRAPH_ZOOM_MAX, Math.max(GRAPH_ZOOM_MIN, zoom))
}

/** GRAPH_FRAME_ATTRIBUTE is where the canvas keeps the picture's own frame: the
 * `viewBox` at zoom 1. A pan or a zoom is written **onto the element it is drawn
 * on** without a redraw, so the gesture has to know the frame the viewBox was
 * scaled from -- the `<svg>` attribute is where that frame survives the gesture,
 * and reading it back is what lets the next gesture land on the same picture and
 * lets `moveView` hand the entry the pan and zoom to store. */
export const GRAPH_FRAME_ATTRIBUTE = 'data-frame'

/** ViewBoxNumbers is one `viewBox` as four numbers. */
export interface ViewBoxNumbers {
  readonly x: number
  readonly y: number
  readonly width: number
  readonly height: number
}

/** viewBoxNumbers reads a `viewBox` string back as four numbers, and `null` for
 * one it cannot read: an element drawn without a frame, or one a gesture wrote
 * over. It is the read side of the notation `coord`/`viewBoxOf` write. */
export function viewBoxNumbers(text: string): ViewBoxNumbers | null {
  const parts = text.trim().split(/\s+/).map(Number)
  if (parts.length !== 4 || parts.some((each) => !Number.isFinite(each))) return null
  const [x, y, width, height] = parts as [number, number, number, number]
  if (width <= 0 || height <= 0) return null
  return { x, y, width, height }
}

/**
 * ViewGesture is one pan or zoom a person made on the canvas, in the picture's
 * own coordinates: a pan names how far the view moved, and a zoom names the
 * factor the view's width is divided by (so `GRAPH_ZOOM_STEP` is one step in).
 *
 * It is a value rather than a callback because the three gestures -- a drag, a
 * two-finger scroll and a pinch/Ctrl-scroll -- differ only in the numbers they
 * arrive with, and the drawing they end in must be the same one
 * (`wheelViewGesture`, `moveView`).
 */
export type ViewGesture =
  | { readonly kind: 'pan'; readonly dx: number; readonly dy: number }
  | { readonly kind: 'zoom'; readonly step: number }

/** WheelViewEvent is the three fields a wheel event carries that a view gesture
 * reads. It is `entry.ts`'s `WheelEventLike` minus the `preventDefault` the
 * caller still needs, declared structurally so a case can drive it with an
 * object it built. */
export interface WheelViewEvent {
  readonly deltaX: number
  readonly deltaY: number
  readonly ctrlKey: boolean
}

/**
 * wheelViewGesture is what one wheel event means on the canvas: `ctrlKey` is a
 * pinch or a Ctrl-scroll and zooms, and a plain two-finger scroll **pans** -- a
 * browser reports both as a wheel event and the modifier is the only thing that
 * tells them apart. The sign is the window's own: a scroll down moves the
 * picture down (the content follows the fingers), and the delta's magnitude is
 * not read for the reason `GRAPH_ZOOM_STEP` is a step and not a rate.
 *
 * `null` is a wheel that moved nothing.
 */
export function wheelViewGesture(event: WheelViewEvent): ViewGesture | null {
  if (event.deltaY === 0 && event.deltaX === 0) return null
  if (event.ctrlKey) return { kind: 'zoom', step: event.deltaY < 0 ? GRAPH_ZOOM_STEP : 1 / GRAPH_ZOOM_STEP }
  return { kind: 'pan', dx: -event.deltaX, dy: -event.deltaY }
}

/**
 * moveView applies one gesture **to the canvas element itself**: the picture's
 * `viewBox` is rewritten in place, and no node, edge or band is rebuilt. That is
 * the whole point of pan and zoom here -- a redraw would rebuild every element
 * and lose the identity a gesture must not disturb (GF6).
 *
 * The zoom is clamped to the picture's own frame (`GRAPH_ZOOM_MIN`/
 * `GRAPH_ZOOM_MAX` around it), and it keeps the view's centre: a step in the
 * middle of the picture stays in the middle. A pan is bounded by nothing -- the
 * surface is the whole picture and a person may look past its edge.
 *
 * A canvas with no frame to read -- one drawn before this attribute, or a
 * gesture on an element a redraw replaced -- is left alone. The pan and zoom the
 * gesture ended on come back (`StoredView`), so the caller can keep them and the
 * next redraw paints the same view.
 */
export function moveView(canvas: ElementLike, gesture: ViewGesture): StoredView | null {
  const frame = viewBoxNumbers(canvas.getAttribute(GRAPH_FRAME_ATTRIBUTE) ?? '')
  const view = viewBoxNumbers(canvas.getAttribute('viewBox') ?? '')
  if (frame === null || view === null) return null
  const next = gesture.kind === 'pan' ? panView(view, gesture.dx, gesture.dy) : zoomView(frame, view, gesture.step)
  canvas.setAttribute('viewBox', `${coord(next.x)} ${coord(next.y)} ${coord(next.width)} ${coord(next.height)}`)
  return panZoomOf(frame, next)
}

/** StoredView is the view a gesture left, as the screen keeps it: the pan and the
 * zoom a redraw paints the canvas from (`viewBoxOf`). The entry stores what
 * `moveView` hands back, so a redraw that something else caused -- a selection,
 * a poll, a tab -- draws the picture where the gesture put it. */
export interface StoredView {
  readonly pan: GraphPan
  readonly zoom: number
}

/** panZoomOf reads a `viewBox` back into the pan and zoom it represents about a
 * frame: the zoom is the frame's width over the view's, and the pan is how far
 * the view's centre sits from the frame's. A zoom keeps the pan (it scales about
 * the view's own centre), which is what lets the two be stored apart. */
export function panZoomOf(frame: ViewBoxNumbers, view: ViewBoxNumbers): StoredView {
  return {
    zoom: frame.width / view.width,
    pan: {
      x: view.x + view.width / 2 - (frame.x + frame.width / 2),
      y: view.y + view.height / 2 - (frame.y + frame.height / 2),
    },
  }
}

/** panView is a view moved by a delta in the picture's own units. */
function panView(view: ViewBoxNumbers, dx: number, dy: number): ViewBoxNumbers {
  return { x: view.x + dx, y: view.y + dy, width: view.width, height: view.height }
}

/** zoomView is a view scaled by a factor, centred on the view it replaces, with
 * its width bounded so the scale stays inside `GRAPH_ZOOM_MIN`/`GRAPH_ZOOM_MAX`
 * of the picture's frame. The ratio is kept, so a picture drawn to a frame's
 * aspect stays that aspect at every step. */
function zoomView(frame: ViewBoxNumbers, view: ViewBoxNumbers, step: number): ViewBoxNumbers {
  const zoom = frame.width / view.width
  const width = frame.width / clampZoom(zoom * step)
  const height = width * (view.height / view.width)
  return {
    x: view.x + (view.width - width) / 2,
    y: view.y + (view.height - height) / 2,
    width,
    height,
  }
}

/**
 * minimumCanvas is the picture's own extent at `GRAPH_MIN_SCALE`, which is the
 * size the canvas carries as its `width`/`height` **attributes**.
 *
 * **It is the element's intrinsic size rather than a width it is held at**: the
 * stylesheet draws the canvas at the pane's width (`width: 100%`) with the
 * picture's ratio deciding its height, so these two numbers are what give it that
 * ratio with the stylesheet absent, and what `graph.test.ts` reads the floor off.
 *
 * The width is the whole picture's and not one level's or one stream's: the
 * picture is as wide as its widest row plus the bands and the boxes around it,
 * and a floor computed from anything narrower would leave the columns that made
 * it wide drawn under the bound it was supposed to keep.
 *
 * It is the picture's own extent and not the frame's: the frame is the picture
 * scaled by the zoom, and the zoom is the operator's own control -- the one they
 * use to go below this floor, and the one `GRAPH_ZOOM_MIN` bounds.
 */
function minimumCanvas(bounds: Rect): { readonly width: number; readonly height: number } {
  return { width: bounds.width * GRAPH_MIN_SCALE, height: bounds.height * GRAPH_MIN_SCALE }
}

/** TAB_ALL is the All tab's key, and TAB_STREAM_PREFIX qualifies a stream's own
 * name as a stream's.
 *
 * The prefix is not decoration: a stream is called whatever a checkout likes,
 * `all` included, and a key that could name two tabs is a key the entry would be
 * reading as a guess. With the prefix the two are disjoint -- All's key never
 * begins with `stream:` and a stream's always does -- so the map is a bijection
 * and `tabOf` is its inverse. */
export const TAB_ALL = 'all'
export const TAB_STREAM_PREFIX = 'stream:'

/** tabKey is a tab as an attribute value. */
export function tabKey(tab: GraphTab): string {
  return tab === null ? TAB_ALL : `${TAB_STREAM_PREFIX}${tab}`
}

/** tabOf is `tabKey`'s inverse, and the entry is its only caller. A key that is
 * neither All nor a prefixed stream is All: the key is read off a button this
 * console drew, and a key this build does not know is not a tab it will invent. */
export function tabOf(key: string): GraphTab {
  if (key === TAB_ALL) return null
  return key.startsWith(TAB_STREAM_PREFIX) ? key.slice(TAB_STREAM_PREFIX.length) : null
}

// ---------------------------------------------------------------------------
// The drawing's parts
// ---------------------------------------------------------------------------

/** header draws the heading, the toolbar and the note. */
function header(factory: ScreenFactory, picture: GraphPicture): ScreenElement {
  const element = make(factory, 'header', 'graph-header')
  literal(cell(element, factory, 'h1', 'graph-title'), GRAPH_TITLE)

  // The toolbar is the screen's controls in one row: the stream filter, and the
  // three buttons beside it. It is one region because that is what it is -- a
  // reader who tabs into it meets the filter and then the controls, and the
  // stylesheet lays the four out as one line.
  const toolbar = cell(element, factory, 'div', 'graph-toolbar')
  toolbar.append(scopeControl(factory, picture.state))
  const streams = filter(factory, picture)
  if (streams !== null) toolbar.append(streams)
  const actions = cell(toolbar, factory, 'div', 'graph-actions')
  const view = cell(actions, factory, 'button', 'graph-view')
  view.setAttribute('type', 'button')
  view.setAttribute('data-view', picture.state.view)
  view.setAttribute('title', GRAPH_VIEW_NAMES[picture.state.view])
  literal(view, GRAPH_VIEW_LABELS[picture.state.view])

  const refresh = cell(actions, factory, 'button', 'graph-refresh')
  refresh.setAttribute('type', 'button')
  literal(refresh, GRAPH_REFRESH_LABEL)

  // Fit is the canvas's own control: there is no viewBox to reset while the list
  // is up, and a button that did nothing would be a control that does nothing.
  if (picture.state.view === 'graph') {
    const fit = cell(actions, factory, 'button', 'graph-fit')
    fit.setAttribute('type', 'button')
    literal(fit, GRAPH_FIT_LABEL)
  }

  appendNotice(element, factory, picture.notice)
  if (picture.model.notShown > 0) {
    // One text run and not two slots: the sentence is the console's own, and the
    // count in it is a number this console counted. A console sentence with a
    // count is a sentence, and splitting it into elements would make a reader
    // reassemble it (the same rule `live.ts`'s review heading keeps).
    literal(cell(element, factory, 'p', 'graph-not-shown'), notShownNote(picture.model.notShown))
  }
  return element
}

/**
 * scopeControl is the Graph's scope dropdown: one option per scope, the one in
 * hand selected, and the control's own `data-scope` saying which that is.
 *
 * **It is a `<select>` and not the stream filter's segmented control.** What it
 * holds is a set that grows with the installation -- the plan's later tasks add
 * the local and central orchestrators the coordinator's document lists -- where
 * the streams are the checkout's own handful: a button per scope would be a
 * segmented control whose width is the installation's shape.
 *
 * **The control is drawn in both drawings**, because the scope is the screen's
 * own state and not one drawing's: a reader who switches scope and switches back
 * finds the control where they left it, in the same place, rather than a second
 * control of the other drawing's own.
 */
function scopeControl(factory: ScreenFactory, state: GraphState): ScreenElement {
  // The class is spelled here rather than read from `GRAPH_SCOPE_CONTROL_CLASS`,
  // which is the same string the entry wires the control by: the theme's
  // selector scan reads the element a rule may style from the call site's own
  // literals, and a class reached through a constant is a pair it cannot see.
  const control = make(factory, 'select', 'graph-scope-select')
  control.setAttribute('aria-label', GRAPH_SCOPE_LABEL)
  control.setAttribute('data-scope', state.scope)
  for (const scope of GRAPH_SCOPES) {
    const option = cell(control, factory, 'option', 'graph-scope-option')
    option.setAttribute('value', scope)
    // The chosen entry is `selected` in the markup as well as the value the
    // browser will read: a drawing is the state it was made with, and a control
    // whose selection the browser inferred from first-in-the-list would draw the
    // wrong scope on a form the console had not touched.
    if (scope === state.scope) option.setAttribute('selected', 'selected')
    literal(option, scopeLabel(scope))
  }
  return control
}

/** scopeLabel is what the control calls one scope. */
function scopeLabel(scope: GraphScope): string {
  return scope === GRAPH_SCOPE_ALL ? GRAPH_SCOPE_ALL_LABEL : GRAPH_SCOPE_PLAN_LABEL
}

/** appendNotice draws the sentence a **chosen** scope was refused with, under the
 * control that chose it (T3). It is appended only when there is one: a cell that
 * was always there would be a strip every drawing wears. */
function appendNotice(parent: ScreenElement, factory: ScreenFactory, notice: string | null): void {
  if (notice === null) return
  drawn(parent, factory, 'p', sanitizeText(notice, 'sentence', 'graph.read'), 'graph-scope-notice')
}

/**
 * filter draws one segment per stream, then All (the addendum's own order: the
 * document's streams, then everything at once).
 *
 * **It is a segmented control and not a tablist** (console redesign, step 6b).
 * The four buttons the toolbar holds are four controls of one screen, and a tab
 * promises a panel that appears where the tab was: nothing here is a panel, so
 * each segment says `aria-pressed` and the group is one `role="group"` with the
 * one name the set shares. The roving `tabindex` and §4.3's keys stay exactly as
 * they were -- Left and Right, Home and End, each activating what it moves to --
 * because a chosen stream *is* the graph that is drawn: there is no second key to
 * press and no panel to wait for.
 *
 * **It answers nothing at all where there are no tabs** (GW3): a window drawing
 * is one column per plan and has no streams, and a control with no option in it
 * is a control that does nothing. Every `plan status --json` model has tabs (All
 * is always one of them), so the full document's toolbar is what it always was.
 */
function filter(factory: ScreenFactory, picture: GraphPicture): ScreenElement | null {
  if (picture.model.tabs.length === 0) return null
  return streamFilter(factory, picture.model.tabs, picture.model.tab)
}

/**
 * streamFilter is the stream filter as both scopes draw it: one segment per
 * stream, then All, with a press or an arrow key choosing the graph that follows
 * (GV4.1 draws it for the coordinator scope's lanes as well as for the plan
 * scope's columns, which is why the loop is here rather than in either caller).
 *
 * **Every tab of both scopes carries the same key and the same hooks.** `tabKey`
 * spells a tab as `all` or `stream:<name>`, so a stream of a checkout that calls
 * itself `all` is not the All tab, and `tabOf` reads the pair back -- which is
 * what lets the entry wire a press without knowing which scope drew the strip.
 */
function streamFilter(
  factory: ScreenFactory,
  options: readonly GraphTabOption[],
  chosenTab: GraphTab,
): ScreenElement {
  const group = make(factory, 'div', 'graph-filter')
  group.setAttribute('role', 'group')
  group.setAttribute('aria-label', GRAPH_FILTER_LABEL)
  for (const option of options) {
    const button = cell(group, factory, 'button', 'graph-tab')
    button.setAttribute('type', 'button')
    button.setAttribute('data-tab', tabKey(option.tab))
    const chosen = option.tab === chosenTab
    button.setAttribute('aria-pressed', chosen ? 'true' : 'false')
    button.setAttribute('tabindex', chosen ? '0' : '-1')
    drawInto(button, option.label)
  }
  return group
}

/**
 * chips draws the finished releases, grouped by stream: a chip is a button whose
 * click is the only thing that opens a box (the spec: "expand only when
 * clicked"), and an open chip draws the release's tasks as a list -- the one
 * place a finished release's tasks are drawn, because the canvas leaves them out
 * until the chip is open.
 */
function chips(factory: ScreenFactory, picture: GraphPicture): ScreenElement | null {
  if (picture.model.chips.length === 0) return null
  const element = make(factory, 'div', 'graph-chips')
  for (const group of picture.model.chips) {
    const section = cell(element, factory, 'section', 'graph-chip-group')
    section.setAttribute('data-stream', group.stream)
    drawn(section, factory, 'h2', group.label, 'graph-chip-stream')
    const list = cell(section, factory, 'ul', 'graph-chip-list')
    for (const release of group.chips) {
      list.append(chip(factory, picture, release))
    }
  }
  return element
}

/** chip is one finished release: its name, the finished mark, its version, and --
 * when it is open -- the tasks of that release. */
function chip(factory: ScreenFactory, picture: GraphPicture, release: GraphRelease): ScreenElement {
  const item = make(factory, 'li', 'graph-chip-item')
  const key = releaseKey(release.plan, release.version)
  const open = picture.state.expanded.includes(key)
  const button = cell(item, factory, 'button', 'graph-chip')
  button.setAttribute('type', 'button')
  button.setAttribute('data-chip', key)
  button.setAttribute('aria-expanded', open ? 'true' : 'false')
  drawn(button, factory, 'span', release.heading.name, 'graph-chip-name')
  literal(cell(button, factory, 'span', 'graph-chip-mark'), GRAPH_CHIP_MARK)
  drawn(button, factory, 'span', release.heading.version, 'graph-chip-version')
  if (!open) return item
  const plan = planOf(picture.model, release.plan)
  if (plan === null) return item
  const body = cell(item, factory, 'div', 'graph-chip-body')
  literal(cell(body, factory, 'p', 'graph-release-bar'), barText(release))
  const tasks = cell(body, factory, 'ul', 'graph-chip-tasks')
  for (const node of plan.nodes) {
    if (node.release !== release.version) continue
    const row = cell(tasks, factory, 'li', 'graph-chip-task')
    drawn(row, factory, 'span', node.title, 'graph-chip-task-title')
    row.append(words(row, factory, node))
  }
  return item
}

/** planOf finds a plan by its id: the chip's own body is drawn from the plan the
 * model put the release's tasks in. */
function planOf(model: GraphModel, id: string): GraphPlan | null {
  for (const column of model.columns) {
    for (const plan of column.plans) if (plan.id === id) return plan
  }
  return null
}

/**
 * stage puts the drawing and the inspector beside one another: the picture is
 * what the panel is about, and a panel drawn over the canvas -- or under it, out
 * of sight -- would be a reader losing one to read the other.
 *
 * **The panel is drawn only while a task is selected**, so the stage of a graph
 * nobody has selected anything in holds one child and lays out exactly as it did
 * before the panel existed. The list is a drawing like the canvas: a row is
 * selected the same way a card is, and the panel answers for the task either
 * drawing shows.
 */
function stage(factory: ScreenFactory, picture: GraphPicture, drawing: ScreenElement): ScreenElement {
  const element = make(factory, 'div', 'graph-stage')
  element.append(drawing)
  const panel = inspector(factory, picture)
  if (panel !== null) element.append(panel)
  return element
}

/**
 * canvasPane is the box the canvas is read through, and it **never scrolls
 * across** (D2900): the canvas is drawn at the pane's own width (`width: 100%`)
 * and the picture scales with it, so a window narrower than the console opens in
 * draws the picture smaller rather than sideways.
 *
 * **It is a pan surface with a fixed height, and it never scrolls at all.** The
 * pane clips the picture (`overflow: hidden`), and the picture is moved by drag,
 * two-finger scroll, pinch and Ctrl-scroll, each writing the canvas's `viewBox`
 * in place rather than rebuilding it (`moveView`). A fixed height is what lets a
 * pan look past the picture's top and bottom edges; before GF6 nothing bounded
 * the pane and the page carried the whole picture down.
 *
 * **It is drawn around the canvas and around nothing else.** The list is not a
 * picture and has no width of its own to keep, and the coordinator scope draws
 * no canvas at all, so neither of them grows a clip or a pan surface it never
 * uses.
 *
 * The overflow is the stylesheet's (`flight-deck.css`): the pane is a box, and
 * what a box does with its overflow is a rule rather than a value this file can
 * write, `style-src 'self'` admitting no inline style.
 */
function canvasPane(factory: ScreenFactory, drawing: ScreenElement): ScreenElement {
  const pane = make(factory, 'div', 'graph-canvas-pane')
  pane.append(drawing)
  return pane
}

/**
 * inspector draws the panel beside the drawing for the task in hand: the task's
 * title, the words its card carries, the stream it is in, its run, what it waits
 * on and what it unblocks, and the two controls the design's panel asks for.
 *
 * **Everything here is text.** The card is a picture and the panel is the same
 * facts spelled out: a reader who cannot see the tone of a boundary, or who never
 * looks at the canvas at all, reads the state, the stream and both ends of every
 * dependency as words.
 *
 * **A related task is a button, and the button draws that task's title.** A task
 * id is a key this screen joins two records on and never spells (the model's own
 * rule), so what a reader reads is the title the model already sanitized for the
 * card; the key is carried in `data-key` for the entry, which selects that card
 * on a press. A need the plan names but the model does not hold -- a bound
 * dropped it -- is not drawn: there is no title to draw and no card to select.
 *
 * Pause is `disabledWrite`: a control the design asks for and this release cannot
 * make (no allow-list names it), drawn so the panel is the shape the design asks
 * for and drawn disabled, with the console's own sentence in `title` and no
 * listener at all.
 */
function inspector(factory: ScreenFactory, picture: GraphPicture): ScreenElement | null {
  const found = selectedTask(picture)
  if (found === null) return null
  const { plan, column, node } = found
  const door = doorFor(node, picture.runs)
  const panel = make(factory, 'aside', 'graph-inspector')
  panel.setAttribute('aria-label', GRAPH_INSPECTOR_LABEL)
  // The panel itself is focusable, and that is for the press that selects a task
  // the drawing does not draw: a task of a shut finished release has no card on
  // the canvas, and the keyboard has to land on the panel rather than on `<body>`
  // (design section 4.3). It is not in the tab order: `-1` is reachable by a
  // script and by nothing else.
  panel.setAttribute('tabindex', '-1')
  drawn(panel, factory, 'h2', node.title, 'graph-inspector-title')

  const words = cell(panel, factory, 'div', 'graph-inspector-words')
  for (const word of node.words) markWord(cell(words, factory, 'span', 'graph-inspector-word'), word)

  const facts = cell(panel, factory, 'dl', 'graph-inspector-facts')
  drawn(fact(facts, factory, GRAPH_STREAM_FACT), factory, 'span', column.label, 'graph-inspector-stream')
  const run = fact(facts, factory, GRAPH_RUN_FACT)
  // The suffix the plan wrote when there is one, and the console's own sentence
  // about why nothing opens when there is not: the card says the second half in a
  // tooltip, and the panel -- which is text -- spells it out.
  if (node.run.ok && node.run.text !== '') drawn(run, factory, 'span', node.run, 'graph-inspector-run')
  else literal(cell(run, factory, 'span', 'graph-inspector-run'), door.because)
  needsOf(facts, factory, plan, node)
  unblocksOf(facts, factory, plan, node)

  const actions = cell(panel, factory, 'div', 'graph-inspector-actions')
  if (door.run !== null) {
    const open = cell(actions, factory, 'button', 'graph-inspector-open')
    open.setAttribute('type', 'button')
    open.setAttribute('data-run-id', door.run)
    open.setAttribute('title', GRAPH_RUN_OPENS)
    literal(open, GRAPH_OPEN_RUN_LABEL)
  }
  actions.append(disabledWrite(factory, 'graph-inspector-pause', GRAPH_PAUSE_LABEL))
  return panel
}

/** fact is one row of the panel's own list: the console's own label, and the
 * value that answers it. It answers the `dd` and not the `dt`, because every
 * caller draws its value there. */
function fact(facts: ScreenElement, factory: ScreenFactory, label: string): ScreenElement {
  literal(cell(facts, factory, 'dt'), label)
  return cell(facts, factory, 'dd')
}

/** needsOf draws what the selected task waits on: one button per task, and the
 * console's own word when the plan gives it none. */
function needsOf(facts: ScreenElement, factory: ScreenFactory, plan: GraphPlan, node: GraphNode): void {
  const tasks = node.needs.map((id) => nodeOf(plan, id)).filter((each): each is GraphNode => each !== null)
  related(facts, factory, plan, GRAPH_DEPENDS_ON, 'needs', tasks)
}

/** unblocksOf draws what waits on the selected task -- the same edges read the
 * other way round. Nothing in the model carries them: `needs` is a task's own
 * list, so the plan is walked once and every task that names this one is drawn. */
function unblocksOf(facts: ScreenElement, factory: ScreenFactory, plan: GraphPlan, node: GraphNode): void {
  const tasks = plan.nodes.filter((each) => each.needs.includes(node.id))
  related(facts, factory, plan, GRAPH_UNBLOCKS, 'unblocks', tasks)
}

/** RelatedSide is which end of a dependency a list draws: what the task waits
 * on, or what waits on it. The two are the same edges read the other way round,
 * and they differ only in their words and their hooks. */
type RelatedSide = 'needs' | 'unblocks'

/** related draws one of those two lists under its own label. The hooks are
 * chosen here as literals rather than handed in, so a reader of this file -- and
 * the scan that pairs every rule with the element it draws -- sees the class a
 * list and its buttons carry. */
function related(
  facts: ScreenElement,
  factory: ScreenFactory,
  plan: GraphPlan,
  label: string,
  side: RelatedSide,
  tasks: readonly GraphNode[],
): void {
  const value = fact(facts, factory, label)
  if (tasks.length === 0) {
    literal(cell(value, factory, 'span', 'graph-inspector-none'), GRAPH_INSPECTOR_NONE)
    return
  }
  const waiting = side === 'needs'
  const list = cell(value, factory, 'ul', waiting ? 'graph-inspector-needs' : 'graph-inspector-unblocks')
  for (const task of tasks) {
    const button = cell(
      cell(list, factory, 'li'),
      factory,
      'button',
      waiting ? 'graph-inspector-need' : 'graph-inspector-unblock',
    )
    button.setAttribute('type', 'button')
    button.setAttribute('data-key', nodeKey(plan.id, task.id))
    drawn(button, factory, 'span', task.title, 'graph-inspector-task-title')
  }
}

/** nodeOf is a task of a plan by its id, or `null` for an id the model does not
 * hold -- `plan status` writes a need for a task this read's bound dropped. */
function nodeOf(plan: GraphPlan, id: string): GraphNode | null {
  for (const node of plan.nodes) if (node.id === id) return node
  return null
}

/** selectedTask is the task the state names, with the plan and the column it was
 * drawn from: the panel's own lookup, and `null` while nothing is selected and
 * for a key this model no longer holds (a read can drop the task a selection was
 * made on).
 *
 * **A window's own card is not a task and is not found here** (GW3): the panel is
 * a panel about a task -- its run, what it waits on, what it unblocks -- and none
 * of those is a fact about the plan's "N done" count or a "+N more" cut, whose
 * gesture is the page behind them rather than a selection. */
function selectedTask(picture: GraphPicture): { plan: GraphPlan; column: GraphColumn; node: GraphNode } | null {
  const selected = picture.state.selected
  if (selected === null) return null
  for (const column of picture.model.columns) {
    for (const plan of column.plans) {
      for (const node of plan.nodes) {
        if (node.page !== null) continue
        if (nodeKey(plan.id, node.id) === selected) return { plan, column, node }
      }
    }
  }
  return null
}

/**
 * legend names what the picture draws, under it: every state a card can carry,
 * and the two kinds of line.
 *
 * **It is a key to the drawing and not a second drawing of it.** The word is the
 * fact (§3.5: no state is a colour alone) and the swatch beside it is the shape a
 * reader scans for -- the boundary a state's card is drawn with. Nothing here is
 * a figure the graph computed: it is the console's own vocabulary, which is why
 * it is drawn even while the canvas has nothing in it.
 */
function legend(factory: ScreenFactory): ScreenElement {
  const element = make(factory, 'div', 'graph-legend')
  literal(cell(element, factory, 'h2', 'graph-legend-title'), GRAPH_LEGEND_TITLE)
  const list = cell(element, factory, 'ul', 'graph-legend-list')
  for (const word of GRAPH_LEGEND_WORDS) legendItem(factory, list, word, { state: word })
  legendItem(factory, list, GRAPH_DEPENDS_ON, { edge: 'dependency' })
  legendItem(factory, list, GRAPH_CRITICAL_PATH, { edge: 'critical' })
  return element
}

/** LegendKey is which kind of mark a line of the legend stands for: a state a
 * card can carry, or one of the two kinds of edge. */
type LegendKey = { readonly state: StateWord } | { readonly edge: string }

/** legendItem is one line of it: the swatch, then the word it stands for. The
 * word is the line and the swatch is `aria-hidden`, or a reader who hears the
 * legend hears every state twice.
 *
 * **The swatch's attribute is written by name and not from the key.** A state's
 * swatch and an edge's are two different facts under two different attributes,
 * and the stylesheet draws them differently (a boundary and a line); a name
 * assembled from a parameter would be a name a reader of this file -- and the
 * scan that reads every attribute a screen writes -- cannot see. */
function legendItem(
  factory: ScreenFactory,
  list: ScreenElement,
  spelling: string,
  key: LegendKey,
): void {
  const item = cell(list, factory, 'li', 'graph-legend-item')
  const swatch = cell(item, factory, 'span', 'graph-legend-swatch')
  swatch.setAttribute('aria-hidden', 'true')
  if ('state' in key) swatch.setAttribute('data-state', key.state)
  else swatch.setAttribute('data-edge', key.edge)
  literal(cell(item, factory, 'span', 'graph-legend-word'), spelling)
}

/**
 * canvas is the picture: the stream bands, the release boxes, the edges and the
 * nodes, in that order, so a band is behind the row it names, a box is behind
 * the tasks in it and an edge is behind every card.
 *
 * `null` is the honest answer for a graph with nothing placed -- a layout the
 * worker did not answer, or a model with no node. It is not an empty canvas: the
 * screen draws the list and `GRAPH_NO_CANVAS` instead, because an empty canvas
 * and a graph with nothing in it look the same and mean two different things.
 */
function canvas(factory: GraphFactory, picture: GraphPicture): ScreenElement | null {
  if (picture.positions === null) return null
  const placed = new Map<string, Rect>()
  for (const node of picture.positions.nodes) {
    placed.set(node.id, { x: node.x, y: node.y, width: node.width, height: node.height })
  }
  const bands = streamBands(picture, placed)
  const bounds = contentBounds(
    picture.model,
    placed,
    bands.map((one) => one.rect),
  )
  if (bounds === null) return null

  const svg = makeNS(factory, 'svg', 'graph-canvas')
  svg.setAttribute('role', 'group')
  svg.setAttribute('aria-label', GRAPH_CANVAS_LABEL)
  svg.setAttribute('viewBox', viewBoxOf(bounds, picture.state.zoom, picture.state.pan))
  // The frame a gesture scales from: the whole picture at zoom 1, kept beside
  // the viewBox so a pan or a zoom can be written onto this element without a
  // redraw (`moveView`).
  svg.setAttribute(GRAPH_FRAME_ATTRIBUTE, viewBoxOf(bounds, 1))
  // The canvas's own size, as geometry rather than a style (`style-src 'self'`
  // backs none): the whole picture at `GRAPH_MIN_SCALE`. It is the element's
  // **intrinsic size**, which is the ratio the stylesheet's `width: 100%` and
  // `height: auto` draw the picture at the pane's width with -- and the floor
  // `graph.test.ts` reads the picture's scale off.
  const minimum = minimumCanvas(bounds)
  geometry(svg, 'width', minimum.width)
  geometry(svg, 'height', minimum.height)

  for (const one of bands) svg.append(band(factory, one))

  const stop = doorStop(picture, drawnKeys(picture, 'canvas'))
  for (const column of picture.model.columns) {
    for (const plan of column.plans) drawPlan(factory, svg, picture, plan, placed, stop)
  }
  return svg
}

/** drawPlan appends one plan's release boxes, its edges and its nodes. */
function drawPlan(
  factory: GraphFactory,
  svg: ScreenElement,
  picture: GraphPicture,
  plan: GraphPlan,
  placed: ReadonlyMap<string, Rect>,
  stop: string | null,
): void {
  const shown = visibleNodes(picture, plan)
  for (const box of releaseBoxes(picture, plan, placed, shown)) {
    svg.append(releaseBox(factory, box))
  }
  // The edges next, so a card is drawn over the line that ends at it.
  for (const edge of plan.edges) {
    if (!shown.has(nodeKey(plan.id, edge.from)) || !shown.has(nodeKey(plan.id, edge.to))) continue
    const route = picture.positions?.edges.find((each) => each.id === edgeKey(plan.id, edge.from, edge.to))
    if (route === undefined) continue
    const path = pathOf(route.sections)
    if (path === '') continue
    const group = makeNS(factory, 'g', 'graph-edge')
    // A selected node highlights the cross-release edges that touch it, which is
    // the spec's "they highlight when a task is selected": the fact is on the
    // edge, so a rule can draw it without knowing which node was clicked.
    const touching = picture.state.selected === nodeKey(plan.id, edge.from) || picture.state.selected === nodeKey(plan.id, edge.to)
    group.setAttribute('data-cross', edge.crossRelease ? 'true' : 'false')
    group.setAttribute('data-critical', edge.critical ? 'true' : 'false')
    group.setAttribute('data-selected', touching ? 'true' : 'false')
    const line = makeNS(factory, 'path', 'graph-edge-path')
    line.setAttribute('d', path)
    group.append(line)
    svg.append(group)
  }
  for (const node of plan.nodes) {
    if (!shown.has(nodeKey(plan.id, node.id))) continue
    const rect = placed.get(nodeKey(plan.id, node.id))
    if (rect === undefined) continue
    svg.append(nodeCard(factory, picture, plan, node, rect, stop))
  }
}

/** visibleNodes is the nodes of a plan the canvas draws: every task of a release
 * that has not finished, plus the tasks of a finished release whose chip is open.
 *
 * A finished release's tasks are **not** drawn while its chip is shut -- that is
 * what the chip is for -- and they are not laid out either (`layoutModel`), so a
 * shut chip costs the picture nothing and opening one lays out the column that
 * owns it. A task the plan gives no version is not a finished release's and is
 * always drawn.
 */
function visibleNodes(picture: GraphPicture, plan: GraphPlan): ReadonlySet<string> {
  return shownNodes(picture.model, plan, picture.state.expanded)
}

/**
 * shownNodes is `visibleNodes` at its own level: which of a plan's nodes the
 * engine and the canvas are given, out of the model, the plan and the chips the
 * operator has open. The screen asks it twice and for two different things --
 * what to lay out (`layoutModel`) and what to draw (`drawPlan`) -- so the two
 * can never disagree about a task a shut chip hides.
 */
function shownNodes(model: GraphModel, plan: GraphPlan, expanded: readonly string[]): ReadonlySet<string> {
  const finished = finishedVersions(model, plan.id)
  const open = new Set(expanded)
  const shown = new Set<string>()
  for (const node of plan.nodes) {
    if (finished.has(node.release) && !open.has(releaseKey(plan.id, node.release))) continue
    shown.add(nodeKey(plan.id, node.id))
  }
  return shown
}

/**
 * layoutModel is the graph the engine is asked about: the model with the nodes a
 * shut chip hides taken out, and the edges whose two ends are not both drawn with
 * them (D3717, F28).
 *
 * **A hidden node is not laid out.** The canvas does not draw a finished
 * release's tasks until its chip is open (`shownNodes`), so placing them would
 * ask the engine for boxes nobody sees -- and, before the layout was layered, a
 * thousand of them were the phantom-edged rows the row wrap existed for. What a
 * chip costs when it opens is this column's own structure hash changing and that
 * one stream being laid out again, which is the cache's ordinary work. The model
 * itself is untouched: the list drawing still spells every task of every plan.
 */
function layoutModel(model: GraphModel, state: GraphState): GraphModel {
  const columns = model.columns.map((column) => ({
    ...column,
    plans: column.plans.map((plan) => {
      const shown = shownNodes(model, plan, state.expanded)
      if (shown.size === plan.nodes.length) return plan
      const nodes = plan.nodes.filter((node) => shown.has(nodeKey(plan.id, node.id)))
      const kept = new Set(nodes.map((node) => node.id))
      return { ...plan, nodes, edges: plan.edges.filter((edge) => kept.has(edge.from) && kept.has(edge.to)) }
    }),
  }))
  return { ...model, columns }
}

/**
 * shapeOf is the structure of the picture the engine would be asked about, as
 * one string: every column's own hash (`structureHash`), in the picture's own
 * order, joined. It is the key `GraphLayout` caches its runs by, joined so that
 * one string covers the whole picture.
 *
 * **The screen keeps the positions it holds against this** (D3717): a read whose
 * shape is the one already laid out paints with the positions in hand and asks
 * the engine nothing, and a read that changed which nodes the engine is given (a
 * chip, a page, a tab, a plan task) is the one that lays out.
 */
function shapeOf(model: GraphModel): string {
  return model.columns.map(structureHash).join('|')
}

/**
 * drawnKeys is the tasks one drawing draws, as their layout keys, in the order
 * the tab order sees them -- the order both drawings append their doors in, which
 * is the order the entry walks them with the arrow keys.
 *
 * The two drawings do not draw the same set: the canvas leaves a finished
 * release's tasks out until its chip is open (`visibleNodes`), and the list draws
 * every task of every plan.
 */
function drawnKeys(picture: GraphPicture, drawing: 'canvas' | 'list'): readonly string[] {
  const drawn: string[] = []
  for (const column of picture.model.columns) {
    for (const plan of column.plans) {
      const shown = drawing === 'canvas' ? visibleNodes(picture, plan) : null
      for (const node of plan.nodes) {
        const key = nodeKey(plan.id, node.id)
        if (shown === null || shown.has(key)) drawn.push(key)
      }
    }
  }
  return drawn
}

/**
 * doorStop is the one door a drawing puts in the tab order: the selected task
 * when this drawing draws it, and the **first** door it draws otherwise.
 *
 * **A group with no stop is a group the keyboard cannot enter at all**, which is
 * the one thing a roving `tabindex` may not do -- the rule the navigation's own
 * `markButtons` keeps, and the failure the doors had: nothing is selected when
 * the screen opens, and with every door at `-1` no task could be selected, no run
 * opened and the arrow walk never started. The fallback is a stop and not a
 * selection: the first door is where the keyboard enters, and it is not drawn as
 * chosen.
 *
 * The selected task may be a door this drawing does not draw -- a plan read can
 * finish the release it is in, and the canvas leaves a finished release's tasks
 * out -- so the fallback is what the drawing has rather than what the state says.
 */
function doorStop(picture: GraphPicture, drawn: readonly string[]): string | null {
  const selected = picture.state.selected
  if (selected !== null && drawn.includes(selected)) return selected
  return drawn[0] ?? null
}

/** finishedVersions is the versions a plan has shipped: the model's chips are
 * exactly the finished releases, and a plan's own `releases` are the unfinished
 * ones. */
function finishedVersions(model: GraphModel, plan: string): ReadonlySet<string> {
  const versions = new Set<string>()
  for (const group of model.chips) {
    for (const chip of group.chips) if (chip.plan === plan) versions.add(chip.version)
  }
  return versions
}

/** releasesOf is a plan's releases by version: its own unfinished boxes, and the
 * chips it contributed -- so a box's heading is the model's own sanitized parts
 * whichever kind of release it is. */
function releasesOf(picture: GraphPicture, plan: GraphPlan): ReadonlyMap<string, GraphRelease> {
  const releases = new Map<string, GraphRelease>()
  for (const release of plan.releases) releases.set(release.version, release)
  for (const group of picture.model.chips) {
    for (const chip of group.chips) if (chip.plan === plan.id) releases.set(chip.version, chip)
  }
  return releases
}

interface ReleaseBox {
  readonly key: string
  readonly release: GraphRelease
  readonly rect: Rect
}

/** releaseBoxes is the boxes to draw for one plan: one per release with a task on
 * the picture, in the model's own release order. */
function releaseBoxes(
  picture: GraphPicture,
  plan: GraphPlan,
  placed: ReadonlyMap<string, Rect>,
  shown: ReadonlySet<string>,
): readonly ReleaseBox[] {
  const boxes: ReleaseBox[] = []
  for (const [version, release] of releasesOf(picture, plan)) {
    const rects: Rect[] = []
    for (const node of plan.nodes) {
      if (node.release !== version) continue
      if (!shown.has(nodeKey(plan.id, node.id))) continue
      const rect = placed.get(nodeKey(plan.id, node.id))
      if (rect !== undefined) rects.push(rect)
    }
    const rect = boxOf(rects)
    if (rect === null) continue
    boxes.push({ key: releaseKey(plan.id, version), release, rect })
  }
  return boxes
}

/** RELEASE_PARTS is a release heading's three parts, in the order both drawings
 * put them: the class each part carries, and the value it holds. The class names
 * are the same in the box and in the list, so one rule styles both. */
function releaseParts(release: GraphRelease): readonly (readonly [string, Sanitized])[] {
  return [
    ['graph-release-stream', release.heading.stream],
    ['graph-release-name', release.heading.name],
    ['graph-release-version', release.heading.version],
  ]
}

/** releaseBox is one release's box: the rectangle the tasks sit in, the heading
 * above them, and the bar under it. */
function releaseBox(factory: GraphFactory, box: ReleaseBox): ScreenElement {
  const group = makeNS(factory, 'g', 'graph-release')
  group.setAttribute('data-release', box.key)
  const outline = makeNS(factory, 'rect', 'graph-release-box')
  place(outline, box.rect)
  outline.setAttribute('rx', '8')
  group.append(outline)

  const head = makeNS(factory, 'text', 'graph-release-heading')
  geometry(head, 'x', box.rect.x + 8)
  geometry(head, 'y', box.rect.y + 13)
  for (const [className, value] of releaseParts(box.release)) {
    drawnNS(head, factory, 'tspan', value, className)
  }
  group.append(head)

  const bar = makeNS(factory, 'text', 'graph-release-bar')
  geometry(bar, 'x', box.rect.x + 8)
  geometry(bar, 'y', box.rect.y + 26)
  literal(bar, barText(box.release))
  group.append(bar)
  return group
}

/**
 * cardLabel is what a reader who cannot see the card is told it is: the title
 * **whole** and every word the card draws.
 *
 * The drawing cuts the title at three lines and the model cuts it again at
 * `GRAPH_MAX_TITLE_CODE_POINTS`, so the card is not a name -- it is a picture of
 * one, and a screen reader handed the `tspan`s would read a sentence that stops
 * mid-word. `critical` is here for the same reason its close cousin
 * `data-critical` exists: its mark is the glow, which is `aria-hidden`, and a
 * word in a name is the only place that fact can survive with no colour and no
 * motion.
 */
function cardLabel(node: GraphNode): string {
  const title = cardTitle(node)
  return node.words.length === 0 ? title : [title, ...node.words].join(', ')
}

/**
 * cardTitle is the text a card is named by: the model's own title, or -- where
 * that title holds no word a reader could read -- the task's id.
 *
 * A title of whitespace alone is `ok` to the model and wraps to no word at all,
 * so naming a card by it names it by a blank, which is a card a reader is told
 * nothing about -- it is a stop in the tab order that announces no name at all.
 * The task's id is what such a card can still be told apart by.
 */
function cardTitle(node: GraphNode): string {
  if (!node.title.ok) return UNAVAILABLE_MARK
  return wrapWords(node.title.text).length === 0 ? node.id : node.title.text
}

/**
 * nodeCard is one task's box: its title, its words, its pull request number and
 * its run, and -- when the gesture would do nothing -- the sentence saying why.
 *
 * The card carries `data-key` (its layout key), `data-state` (its first word),
 * `data-critical` (whether it is on the plan's critical path, which its first
 * word cannot say) and, when a gesture opens a run, `data-run-id` (the run the
 * console's own list resolved the suffix to). It carries **no destination**: the
 * design's §5.1 rule 2 and gap 7 leave the console no URL to build, so the pull
 * request is a number and its reason.
 *
 * **A window's own cards are drawn by this same function** (GW3, D3709): their
 * title is the count they state ("7 done", "+4 more", "3 quiet plans"), they have
 * no words and no run, and they carry `data-page` (which card it is) and
 * `data-expand` (whether a page is still left behind it) beside the hooks above.
 * That is the point of drawing them as nodes at all -- they are placed by the
 * engine with the tasks they belong to -- and it is why one function draws both
 * a task and a card.
 *
 * Its `role` is what the keyboard does with it, and nothing else: where there is
 * a run or a page to open, Enter and Space open it and the card is a `button`;
 * where there is not, the arrow keys move over it and no key does anything, and a
 * `button` there would promise a reader a control that is not one.
 */
function nodeCard(
  factory: GraphFactory,
  picture: GraphPicture,
  plan: GraphPlan,
  node: GraphNode,
  rect: Rect,
  stop: string | null,
): ScreenElement {
  const key = nodeKey(plan.id, node.id)
  const door = doorFor(node, picture.runs)
  // What the gesture is worth: a task's card opens the run its suffix resolved
  // to, and a window card opens the page behind it (`doorFor` answers for both,
  // and the two never both apply -- a task's `expand` is null and a card's `run`
  // is empty).
  const opens = door.run !== null || node.expand !== null
  const expandable = node.expand !== null
  const selected = key === picture.state.selected
  // The roving `tabindex` is the drawing's own stop (`doorStop`) and not the
  // selection, which keeps its own attribute below.
  const stopHere = key === stop
  const group = makeNS(factory, 'g', 'graph-node')
  group.setAttribute('data-key', key)
  group.setAttribute('data-state', node.words[0] ?? '')
  group.setAttribute('data-selected', selected ? 'true' : 'false')
  // The path is a fact of its own and not a first word: a critical task that is
  // running says `implementing` in `data-state`, so the pulse's rule has nothing
  // else to select (design section 2.11's attribute table).
  group.setAttribute('data-critical', node.critical ? 'true' : 'false')
  group.setAttribute('tabindex', stopHere ? '0' : '-1')
  group.setAttribute('role', opens ? 'button' : 'group')
  group.setAttribute('aria-label', cardLabel(node))
  if (node.page !== null) {
    group.setAttribute('data-page', node.page)
    group.setAttribute('data-expand', expandable ? 'true' : 'false')
  }
  shift(group, rect.x, rect.y)
  if (door.run !== null) group.setAttribute('data-run-id', door.run)
  else group.append(tooltip(factory, door.because))

  // The glow is drawn **before** the card, because "behind the node" is where the
  // spec puts it: the card's own fill hides the middle of it and what a reader
  // sees is the spill around the card, which is the state's own tone on the
  // boundary and the glow outside it rather than one covering the other.
  if (node.critical) {
    const glow = makeNS(factory, 'rect', 'graph-node-pulse')
    glow.setAttribute('aria-hidden', 'true')
    geometry(glow, 'x', -GRAPH_GLOW_OFFSET)
    geometry(glow, 'y', -GRAPH_GLOW_OFFSET)
    geometry(glow, 'width', rect.width + GRAPH_GLOW_OFFSET * 2)
    geometry(glow, 'height', rect.height + GRAPH_GLOW_OFFSET * 2)
    glow.setAttribute('rx', GRAPH_GLOW_RADIUS)
    group.append(glow)
  }

  const outline = makeNS(factory, 'rect', 'graph-node-box')
  geometry(outline, 'x', 0)
  geometry(outline, 'y', 0)
  geometry(outline, 'width', rect.width)
  geometry(outline, 'height', rect.height)
  outline.setAttribute('rx', GRAPH_NODE_RADIUS)
  group.append(outline)

  // The comet is the card's own border drawn a second time, and the streak is the
  // dash the stylesheet gives it: `pathLength` is what makes that dash a fraction
  // of the perimeter rather than a length in user units, so the stylesheet never
  // has to know how big a card is. Both marks are `aria-hidden`: a moving light is
  // not a fact a reader needs twice, and the word beside it says the same thing
  // (design section 3.5).
  if (node.words[0] !== undefined && GRAPH_RUNNING_WORDS.includes(node.words[0])) {
    const comet = makeNS(factory, 'rect', 'graph-node-comet')
    comet.setAttribute('aria-hidden', 'true')
    comet.setAttribute('pathLength', '100')
    geometry(comet, 'x', 0)
    geometry(comet, 'y', 0)
    geometry(comet, 'width', rect.width)
    geometry(comet, 'height', rect.height)
    comet.setAttribute('rx', GRAPH_NODE_RADIUS)
    group.append(comet)
  }

  // The title is one `text` with a `tspan` per line, each carrying its own x and
  // y: SVG has no wrap, so the lines are the screen's, and a `tspan` is the one
  // element that draws a second line of the same run.
  const title = makeNS(factory, 'text', 'graph-node-title')
  geometry(title, 'x', GRAPH_WORD_SLOT)
  geometry(title, 'y', GRAPH_TITLE_LINE_Y)
  titleLines(node.title).forEach((line, at) => {
    const element = cellNS(title, factory, 'tspan', 'graph-node-title-line')
    geometry(element, 'x', GRAPH_WORD_SLOT)
    geometry(element, 'y', GRAPH_TITLE_LINE_Y + at * GRAPH_TITLE_LINE_HEIGHT)
    literal(element, line)
  })
  group.append(title)

  wordsNS(group, factory, node)

  if (node.prNumber !== null) {
    const number = makeNS(factory, 'text', 'graph-node-pr')
    geometry(number, 'x', GRAPH_PR_SLOT)
    geometry(number, 'y', GRAPH_META_LINE_Y)
    literal(number, `#${String(node.prNumber)}`)
    number.append(tooltip(factory, GRAPH_PR_NO_LINK_REASON))
    group.append(number)
  }
  if (node.run.ok && node.run.text !== '') {
    const run = makeNS(factory, 'text', 'graph-node-run')
    geometry(run, 'x', GRAPH_RUN_SLOT)
    geometry(run, 'y', GRAPH_META_LINE_Y)
    literal(run, `run …${node.run.text}`)
    group.append(run)
  }
  if (node.mark.ok && node.mark.text !== '') {
    const mark = makeNS(factory, 'text', 'graph-node-mark')
    geometry(mark, 'x', GRAPH_MARK_SLOT)
    geometry(mark, 'y', GRAPH_META_LINE_Y)
    drawInto(mark, node.mark)
    group.append(mark)
  }
  return group
}

/**
 * estimateText is one plan's estimate as a person reads it: when the work left
 * is ready, and what it costs -- or, where the plan's money cannot be stated at
 * all, how many tasks it is unknown for (D2723).
 *
 * **It is this screen's sentence over the document's figures**, and it is the
 * CLI's own line read for read: `plan status` prints the same words about the
 * same block (`planEstimateLine`), so the two readings of one plan agree. Every
 * figure in it is drawn through `formatReading` (the console's only formatter),
 * which is what makes a range the document half-carried read `n/a–70 min` rather
 * than a number nobody computed: a range end that is not there is unavailable,
 * never a zero.
 *
 * The minutes are the `count` unit -- whole minutes are all the precision an
 * estimate has, and the unit word is this file's own -- and the money is the
 * `usd` unit, so a cost range reads `$3.00–$5.00` with the sign on each end. The
 * CLI's own line prints whole dollars there; the console draws every money figure
 * to the cent (`availability.ts` is its only formatter, and the spend screens
 * read the same), which is a difference of precision rather than of figure.
 */
function estimateText(estimate: PlanEstimateView): string {
  const ready = `${GRAPH_ESTIMATE_READY} ${rangeText(estimate.readyIn, 'count')} ${GRAPH_ESTIMATE_MINUTES}`
  const cost = estimate.cost === null ? unknownCostText(estimate.unknownTasks) : rangeText(estimate.cost, 'usd')
  return `${ready}, ${cost}`
}

/** rangeText is one range in one unit: its low end, the mark, its high end. */
function rangeText(range: PlanRangeView, unit: Unit): string {
  return `${formatReading(range.low, unit)}${GRAPH_ESTIMATE_RANGE}${formatReading(range.high, unit)}`
}

/** unknownCostText is D2723's answer where the plan's cost could not be computed
 * at all: the count of tasks there is no figure for, and no number that could be
 * mistaken for the plan's cost. */
function unknownCostText(tasks: Reading): string {
  const word = tasks.value === 1 ? GRAPH_ESTIMATE_TASK : GRAPH_ESTIMATE_TASKS
  return `${GRAPH_ESTIMATE_NO_HISTORY} ${formatReading(tasks)} ${word}`
}

/**
 * withheldCost is why the cost half of this plan's line is not drawn, or `null`
 * when it is: the console's own word, where the figure is one **this console
 * withheld** (`estimateCostsWithheld` below, the reduced mode).
 *
 * A cost range the *document* did not carry is `n/a` too, and that one is not
 * this console's doing: it is a reading of its own with its own reason, and it
 * needs no word from here. The two are told apart by the reason on the reading,
 * which is what keeps this from putting the console's sentence on a gap the CLI
 * left.
 */
function withheldCost(estimate: PlanEstimateView): string | null {
  if (estimate.cost === null) return null
  for (const end of [estimate.cost.low, estimate.cost.high]) {
    if (end.because === GRAPH_ESTIMATE_COST_HIDDEN_WORD) return end.because
  }
  return null
}

/**
 * estimateCostsWithheld is the picture with every plan's **cost** taken out, for
 * a console in the reduced mode (`hidesView(compatibility, 'spend')`).
 *
 * **It is a value rather than a flag threaded through the drawing**, exactly as
 * `live.ts`'s `capsWithheld` is: each end of the range becomes an `unavailable`
 * carrying `GRAPH_ESTIMATE_COST_HIDDEN_WORD`, so the line is composed from
 * figures that are not there -- `ready in 40–70 min, n/a–n/a`, the console's
 * unavailable mark with the reason in the line's `title` -- and no drawing
 * written later can reach a number this model does not hold.
 *
 * **What is deliberately left alone.** The ready-by range (minutes are not money
 * and no mode hides them) and D2723's `no history yet for N task(s)`: a plan
 * with no cost range at all has no money in its line to begin with, and the
 * count of tasks it is unknown for is a count.
 */
export function estimateCostsWithheld(model: GraphModel): GraphModel {
  return {
    ...model,
    columns: model.columns.map((column) => ({ ...column, plans: column.plans.map(costWithheld) })),
  }
}

/** costWithheld is one plan with its cost range replaced by the withheld word,
 * and every other field of the model copied. */
function costWithheld(plan: GraphPlan): GraphPlan {
  if (plan.estimate === null || plan.estimate.cost === null) return plan
  const hidden = unavailable(GRAPH_ESTIMATE_COST_HIDDEN_WORD)
  return { ...plan, estimate: { ...plan.estimate, cost: { low: hidden, high: hidden } } }
}

/**
 * list is the same model as a list: one section per plan, one heading per
 * release with the same "n of m done" bar, and one row per task -- carrying
 * everything the card carries and the whole title with it (F25: the picture's
 * non-visual equivalent).
 *
 * **The estimate is drawn here and not on the canvas**, and that is where the
 * two drawings differ by design rather than by omission: the canvas gives a plan
 * no text of its own (its boxes are releases, its groups are streams), so a
 * figure about a plan has no heading to sit under there, while the list has a
 * section and a heading per plan. A plan whose document carries no estimate
 * draws no line at all.
 */
function list(factory: ScreenFactory, picture: GraphPicture): ScreenElement {
  const element = make(factory, 'div', 'graph-list')
  element.setAttribute('role', 'list')
  element.setAttribute('aria-label', GRAPH_LIST_LABEL)
  const stop = doorStop(picture, drawnKeys(picture, 'list'))
  for (const column of picture.model.columns) {
    for (const plan of column.plans) {
      const section = cell(element, factory, 'section', 'graph-list-plan')
      drawn(section, factory, 'h2', plan.title, 'graph-list-title')
      if (plan.estimate !== null) {
        const line = cell(section, factory, 'p', 'graph-list-estimate')
        literal(line, estimateText(plan.estimate))
        // A figure this console withheld is `n/a` with the reason in the
        // `title`, which is the rule `drawInto` keeps for a reading: this line
        // is composed of readings rather than drawn from one, so it carries it
        // itself.
        const why = withheldCost(plan.estimate)
        if (why !== null) line.setAttribute('title', why)
      }
      for (const release of releasesOf(picture, plan).values()) {
        section.append(listRelease(factory, release))
      }
      const nodes = cell(section, factory, 'ul', 'graph-list-nodes')
      for (const node of plan.nodes) nodes.append(listRow(factory, picture, plan, node, stop))
    }
  }
  return element
}

/** listRelease is a release's own heading in the list: the three parts the box
 * draws, then the same bar. */
function listRelease(factory: ScreenFactory, release: GraphRelease): ScreenElement {
  const heading = make(factory, 'h3', 'graph-list-release')
  for (const [className, value] of releaseParts(release)) {
    drawn(heading, factory, 'span', value, className)
  }
  literal(cell(heading, factory, 'span', 'graph-release-bar'), barText(release))
  return heading
}

/** listRow is one task's row: its title, its words, its mark, its pull request
 * number and its run. It carries the same facts the card does, and the title
 * whole -- the card is where a title is cut, and the list is where it is not.
 *
 * A window card's row is the same door drawn as a row (GW3): its title is the
 * count it states, and `data-page`/`data-expand` say which card it is and whether
 * a page is left behind it -- so the list is the canvas's equal, as it is for
 * every other node. */
function listRow(
  factory: ScreenFactory,
  picture: GraphPicture,
  plan: GraphPlan,
  node: GraphNode,
  stop: string | null,
): ScreenElement {
  const key = nodeKey(plan.id, node.id)
  const door = doorFor(node, picture.runs)
  const expandable = node.expand !== null
  const selected = key === picture.state.selected
  // The roving `tabindex` is the drawing's own stop (`doorStop`), as it is on a
  // card: a row and a card are the same door drawn twice.
  const stopHere = key === stop
  const row = make(factory, 'li', 'graph-row')
  row.setAttribute('role', 'listitem')
  row.setAttribute('data-key', key)
  row.setAttribute('data-state', node.words[0] ?? '')
  row.setAttribute('data-selected', selected ? 'true' : 'false')
  row.setAttribute('tabindex', stopHere ? '0' : '-1')
  // The gesture's own sentence, in the attribute an HTML element keeps a tooltip
  // in -- the same fact the card carries as a `<title>` child.
  row.setAttribute('title', door.because)
  if (door.run !== null) row.setAttribute('data-run-id', door.run)
  if (node.page !== null) {
    row.setAttribute('data-page', node.page)
    row.setAttribute('data-expand', expandable ? 'true' : 'false')
  }
  drawn(row, factory, 'span', node.title, 'graph-row-title')
  row.append(words(row, factory, node))
  if (node.mark.ok && node.mark.text !== '') drawn(row, factory, 'span', node.mark, 'graph-row-mark')
  if (node.prNumber !== null) {
    const number = literal(cell(row, factory, 'span', 'graph-row-pr'), `#${String(node.prNumber)}`)
    number.setAttribute('title', GRAPH_PR_NO_LINK_REASON)
  }
  if (node.run.ok && node.run.text !== '') {
    literal(cell(row, factory, 'span', 'graph-row-run'), `run …${node.run.text}`)
  }
  return row
}

/**
 * renderGraph draws one picture. It is a function of the model, the positions,
 * the state and the run list and of nothing else: two calls with the same four
 * draw the same tree, which is what lets the entry re-draw on a state change
 * without asking the worker anything.
 */
export function renderGraph(factory: GraphFactory, picture: GraphPicture, theme: GraphTheme): ScreenElement {
  const root = make(factory, 'section', 'graph')
  root.setAttribute('data-theme', theme)
  // The section's busy slot, and the first child of every drawing: the Graph's
  // own controls (a stream tab, the refresh) start reads of their own, and a
  // read that answers in twenty seconds needs somewhere to say so **above** the
  // picture rather than under a canvas nobody scrolls to (`renderer/section.ts`).
  // It is empty until a mark or a cache stamp is appended into it, and the
  // stylesheet takes an empty slot out of the layout entirely, so a drawing of a
  // graph nobody is re-reading is the drawing it always was.
  cell(root, factory, 'div', BUSY_SLOT_CLASS)
  root.append(header(factory, picture))
  const group = chips(factory, picture)
  if (group !== null) root.append(group)
  if (picture.model.columns.length === 0) {
    literal(cell(root, factory, 'p', 'graph-empty'), GRAPH_NO_PLANS)
    return root
  }
  if (picture.state.view === 'list') {
    root.append(stage(factory, picture, list(factory, picture)))
    return root
  }
  const drawnCanvas = canvas(factory, picture)
  if (drawnCanvas !== null) {
    root.append(stage(factory, picture, canvasPane(factory, drawnCanvas)))
    // The legend is the canvas's key and is drawn only under it: the list spells
    // every word already, and neither kind of line is in it.
    root.append(legend(factory))
    return root
  }
  // The canvas is the only thing lost when the worker did not place the graph,
  // and the list is still true: it is drawn instead, saying why.
  literal(cell(root, factory, 'p', 'graph-empty'), GRAPH_NO_CANVAS)
  root.append(stage(factory, picture, list(factory, picture)))
  return root
}

// ---------------------------------------------------------------------------
// The coordinator scope's drawing (CG10)
// ---------------------------------------------------------------------------

/**
 * renderScopeGraph draws the **coordinator** scope: the record's stream tabs, the
 * sources with their own states, the record's lanes with their release boxes and
 * their unplaced tasks, then the stored view's records grouped by release, then
 * the read's warnings (GV4.1).
 *
 * **It asks the engine for nothing and draws no canvas.** Nothing here is placed:
 * the reading *is* the drawing, and a worker asked for coordinates nobody draws
 * would be a process started for nothing -- and a second failure mode
 * (`GraphScreen.build`'s list fallback) for a drawing that cannot fail. The
 * record's dependencies are drawn as markers beside the task that needs them, for
 * the same reason and for one more: a lane drawing has no room for a line, and a
 * marker survives the stream filter the tabs apply.
 *
 * It is the plan drawing's sibling and not its variant: the two share the
 * section, the tooltip of the pull request number, the busy slot, the scope
 * control and the stream filter's own control, and nothing else. A plan's cards,
 * bands, boxes and edges are facts about one checkout's document, and the
 * coordinator's document has none of them.
 */
export function renderScopeGraph(factory: ScreenFactory, picture: ScopePicture, theme: GraphTheme): ScreenElement {
  const root = make(factory, 'section', 'graph')
  root.setAttribute('data-theme', theme)
  // The section's busy slot, first child of every drawing of this screen, for
  // `renderGraph`'s reason: the scope control starts a read of its own.
  cell(root, factory, 'div', BUSY_SLOT_CLASS)
  root.append(scopeHeader(factory, picture))
  // The confirmation goes **under the header and over everything else**: it is
  // the one thing on this screen a person has to answer before anything else
  // they do here means what it says, and a sheet below the lanes would be below
  // the fold on a project with three streams.
  if (picture.state.move !== null) {
    root.append(moveSheet(factory, picture.state.move, moveTargets(picture.model)))
  }
  const tabs = scopeTabs(factory, picture)
  if (tabs !== null) root.append(tabs)
  const sources = scopeSources(factory, picture.model)
  if (sources !== null) root.append(sources)
  if (picture.model.releases.length === 0 && picture.model.lanes.length === 0) {
    // A scope with no node at all is its own sentence and never an empty frame:
    // a coordinator whose every source is down answers with no node, and the
    // source rows above this sentence are what tell that apart from an
    // installation that is simply quiet.
    literal(cell(root, factory, 'p', 'graph-empty'), GRAPH_SCOPE_EMPTY)
  }
  for (const lane of picture.model.lanes) root.append(scopeLane(factory, picture, lane))
  for (const release of picture.model.releases) root.append(scopeRelease(factory, picture, release))
  for (const warning of picture.model.warnings) drawn(root, factory, 'p', warning, 'graph-warning')
  if (picture.model.notShown > 0) {
    literal(cell(root, factory, 'p', 'graph-not-shown'), notShownNote(picture.model.notShown))
  }
  return root
}

/**
 * moveTargets is every box a task of this drawing can be moved to: the lanes'
 * own boxes, in the order the drawing puts them, with the record's key for each
 * and the name its heading is drawn by.
 *
 * **It is the drawn lanes and not the document's releases**, because it is the
 * list the keyboard picks a drop target from: a box under a stream tab the
 * operator has filtered away is a box they cannot drop onto with a pointer
 * either, and a select offering it would be a second, better drawing. The
 * unassign is not in this list -- it is the select's last option and not a
 * record's box -- so nothing here carries the empty key a release never has.
 */
function moveTargets(model: ScopeModel): readonly MoveTarget[] {
  const targets: MoveTarget[] = []
  for (const lane of model.lanes) {
    for (const box of lane.boxes) targets.push({ key: box.key, name: box.heading })
  }
  return targets
}

/**
 * scopeHeader draws the coordinator drawing's heading, its one control and the
 * notice.
 *
 * **The stream filter is the record's**, drawn by `scopeTabs` under this header
 * and only when the document names a stream (GV4.1): the coordinator's **stored
 * view** names no stream at all -- its records carry a release string and nothing
 * else -- so a filter built from it would be a control that cannot change the
 * drawing, and before the record existed this scope drew none. The view and fit
 * controls are the canvas's -- the list is the other drawing of a *picture*, and
 * there is no picture here.
 */
function scopeHeader(factory: ScreenFactory, picture: ScopePicture): ScreenElement {
  const element = make(factory, 'header', 'graph-header')
  literal(cell(element, factory, 'h1', 'graph-title'), GRAPH_TITLE)
  const toolbar = cell(element, factory, 'div', 'graph-toolbar')
  toolbar.append(scopeControl(factory, picture.state))
  appendNotice(element, factory, picture.notice)
  return element
}

/** scopeSources draws one row per source the read answered with, or `null` when
 * the document listed none. The group carries the one name the rows share, for
 * `GRAPH_FILTER_LABEL`'s reason: a reader who hears four rows one by one needs
 * to know what they are rows of. */
function scopeSources(factory: ScreenFactory, model: ScopeModel): ScreenElement | null {
  if (model.sources.length === 0) return null
  const element = make(factory, 'div', 'graph-sources')
  element.setAttribute('role', 'group')
  element.setAttribute('aria-label', GRAPH_SOURCES_LABEL)
  for (const source of model.sources) element.append(scopeSource(factory, source))
  return element
}

/**
 * scopeSource is one source's row: its name, the **word** for the state it
 * reported, and the reason it gave.
 *
 * **The state is a word and not a tone** (design §3.5, H10, and the whole point
 * of H3's `sources` array): a source that is down is a state a reader must be
 * able to read off a greyscale screenshot, and the reason beside it is what says
 * *why*. A reason that is empty is drawn as nothing at all rather than as an
 * empty cell -- the CLI writes `""` for a source that gave none, and a blank
 * cell is a reader wondering whether the drawing failed.
 *
 * `data-source` and `data-state` carry the sanitizer's own answer and an empty
 * string where it refused: they are hooks a rule keys on, and a hook is not a
 * second spelling of a document's word.
 */
function scopeSource(factory: ScreenFactory, source: ScopeSource): ScreenElement {
  const row = make(factory, 'div', 'graph-source')
  row.setAttribute('data-source', source.source.ok ? source.source.text : '')
  row.setAttribute('data-state', source.state.ok ? source.state.text : '')
  drawn(row, factory, 'span', source.source, 'graph-source-name')
  stateWord(row, factory, source.state, 'graph-word')
  // **The time the state is worth**, and nothing where the source named none:
  // `stale` says the figures are old and this says how old, which is the one
  // thing the word cannot (the model's own `asOfText` carries the rest).
  if (source.asOf !== null) drawn(row, factory, 'span', source.asOf, 'graph-source-asof')
  if (source.reason.ok && source.reason.text !== '') {
    drawn(row, factory, 'span', source.reason, 'graph-source-reason')
  }
  return row
}

/**
 * scopeTabs draws the record's own stream filter: one segment per lane, then All
 * -- the document's streams and then everything at once, which is the order and
 * the control `filter` already draws for the plan scope (GV4.1).
 *
 * **It is the plan scope's segmented control and not a second one**: the two draw
 * the same classes, the same `data-tab` keys (`tabKey`/`tabOf`), the same
 * `aria-pressed` and the same roving `tabindex`, so the entry wires a press or an
 * arrow key here exactly as it does there. What differs is what a tab costs: the
 * plan scope asks the engine for a layout, and this scope answers from the
 * document in hand -- it has no positions that depend on the filter.
 *
 * It draws nothing when the document names no stream, and that is what keeps a
 * scope this console read before the record existed drawing exactly the picture
 * it always drew: a filter with no stream to filter is a control that cannot
 * change the drawing.
 */
function scopeTabs(factory: ScreenFactory, picture: ScopePicture): ScreenElement | null {
  if (picture.model.tabs.length === 0) return null
  return streamFilter(factory, picture.model.tabs, picture.model.tab)
}

/**
 * scopeLane draws one stream of the record: its own heading, then a release box
 * per release in it, then the tasks nobody has placed (D2114).
 *
 * **A task in no box is drawn rather than left out.** The record writes no
 * document for an unplaced task, so a drawing that only had boxes would drop
 * every task a person has not yet moved -- which is most of them on a project
 * that has just published a plan. They are drawn under the console's own word
 * for the group, beside the plan's version and marked "from the plan", because
 * that version is the artifact's own target and not a release the record holds
 * (D2114).
 */
function scopeLane(factory: ScreenFactory, picture: ScopePicture, lane: ScopeLane): ScreenElement {
  const section = make(factory, 'section', 'graph-scope-lane')
  section.setAttribute('data-stream', lane.stream)
  drawn(section, factory, 'h2', lane.heading, 'graph-scope-lane-heading')
  for (const box of lane.boxes) section.append(scopeBox(factory, picture, box))
  if (lane.unassigned.length > 0) {
    const group = cell(section, factory, 'section', 'graph-scope-unassigned')
    drawn(group, factory, 'h3', lane.unassignedHeading, 'graph-scope-unassigned-heading')
    const list = cell(group, factory, 'ul', 'graph-scope-nodes')
    for (const node of lane.unassigned) list.append(scopeNode(factory, picture, node))
  }
  return section
}

/**
 * scopeBox draws one release box: the record's own name for it, the state the
 * record calls it as a **word** (H10, design §3.5: a finished release is read off
 * a greyscale screenshot and never off a tone), and the tasks placed in it.
 *
 * `data-release` is the record's key for the box -- what a task's own `release`
 * names, so a rule or a test can join the two -- and `data-state` is the record's
 * own word or the empty string where the sanitizer refused it, exactly as a
 * source row's two hooks are: a hook a rule keys on, and never a second spelling
 * of a document's word.
 */
function scopeBox(factory: ScreenFactory, picture: ScopePicture, box: ScopeBox): ScreenElement {
  const section = make(factory, 'section', 'graph-scope-box')
  section.setAttribute('data-release', box.key)
  section.setAttribute('data-state', box.state.ok ? box.state.text : '')
  drawn(section, factory, 'h3', box.heading, 'graph-scope-box-name')
  stateWord(section, factory, box.state, 'graph-word')
  const list = cell(section, factory, 'ul', 'graph-scope-nodes')
  for (const node of box.nodes) list.append(scopeNode(factory, picture, node))
  return section
}

/** scopeRelease is one release's group: its heading -- the version, or the
 * console's own words for a node that names none -- and the nodes in it. It
 * groups the **stored view's** records, which name a release string their own
 * repository wrote; the record's own tasks are drawn in their stream's lanes
 * (GV4.1). */
function scopeRelease(factory: ScreenFactory, picture: ScopePicture, release: ScopeRelease): ScreenElement {
  const section = make(factory, 'section', 'graph-scope-release')
  section.setAttribute('data-release', release.release)
  drawn(section, factory, 'h2', release.heading, 'graph-scope-heading')
  const list = cell(section, factory, 'ul', 'graph-scope-nodes')
  for (const node of release.nodes) list.append(scopeNode(factory, picture, node))
  return section
}

/**
 * scopeNeed is one dependency of a record task, drawn as a word under its row
 * (GV4.1): the stream and the box the needed task is in, so a reader who is
 * looking at one stream still sees what the task waits on.
 *
 * **It carries the two hooks a tone needs and no tone of its own yet.**
 * `data-need-on` is set when the task that needs or the task that is needed is
 * the selected one -- the marker a rule would draw lit and every other faint,
 * which is what makes a row of several dependencies readable -- and `data-cross`
 * says the two ends are in different streams or different boxes, the case the
 * lane drawing cannot show on its own. Nothing selects either hook in this
 * release: the words are the channel the fact travels in (H10), and a rule that
 * dims them is the styling task's, along with §2.11's inventory entry for them.
 *
 * The key is a **key** and never spelled: it is what the selection is compared
 * with, and what a reader sees is the `Sanitized` sentence beside it.
 */
function scopeNeed(factory: ScreenFactory, picture: ScopePicture, node: ScopeNode, need: ScopeNeed): ScreenElement {
  const element = make(factory, 'span', 'graph-scope-need')
  element.setAttribute('data-need', need.key)
  const on = need.key === picture.state.selected || node.key === picture.state.selected
  element.setAttribute('data-need-on', on ? 'true' : 'false')
  if (need.cross) element.setAttribute('data-cross', 'true')
  drawInto(element, need.label)
  return element
}

/**
 * scopeNode is one thing the coordinator's view holds: its title, the kind of
 * thing it is, the repository it is in, its state as a word and -- for a pull
 * request -- the source's own id for it, which is its number.
 *
 * **That cell is text and carries no destination**, exactly as a plan card's
 * number does: no document this console reads names the provider a URL would be
 * built from (design §5.1 rule 2, gap 7), so the cell's tooltip is the console's
 * own sentence saying so. Nothing here reads a `href` or builds one.
 *
 * **The screen draws the value the model sanitized and never a decision of its
 * own about it**: the document carries no number field, so the id is the number,
 * and the class its wire key declares decides what a reader sees -- a coordinator
 * id begins with `<owner>/<name>`, which that class draws as it came, so the cell
 * for `acme/widgets#42` reads `acme/widgets#42` (`graph/model.ts` carries the
 * whole reasoning). What this screen adds is that it neither cuts an id down to
 * its digits nor reformats one: an id is identity rather than prose (D1356).
 *
 * **A coordinator node opens no run**, which is why there is no door on this row
 * and no `data-run-id`: the console's run list is one *installation's* own, and a
 * coordinator node may come from an orchestrator this console has never read.
 * The row is a reading and not a gesture.
 *
 * **A figure kept from the last read says so in words**, immediately after its
 * title: the source above it is drawn in a state that is not `up` -- `down`,
 * `stale`, `unreadable`, or a word this build has no vocabulary for -- and this
 * key is one that document said nothing about (a source that is not up may still
 * list figures of its own, and those rows are the document's), so a reader who
 * saw only the row would read a figure from an older snapshot as one of this
 * one's. `data-kept` is the hook the words come with, in the same two-channel
 * shape every state in this console has (H10).
 *
 * **A record task's row is the one thing here that is a gesture** (GV3.2): it is
 * `draggable`, and it carries the console's own "Move…" button, which is the same
 * move for a keyboard and a screen reader. What the two name is the key above --
 * `data-key` on the row and on the button -- and never a word of the command
 * line: the entry reads the key and a box's `data-release`, and the main process
 * is what turns the two into an argv.
 *
 * **A record task's three own members are drawn beside the same title** (GV4.1):
 * the record's `dangling` mark, the plan's own `version` with the console's
 * "from the plan" beside it, and one marker per dependency. Each is a word and
 * not a tone, and each is drawn from the model's `Sanitized` value -- the screen
 * composes none of them.
 */
function scopeNode(factory: ScreenFactory, picture: ScopePicture, node: ScopeNode): ScreenElement {
  const row = make(factory, 'li', 'graph-scope-node')
  row.setAttribute('role', 'listitem')
  row.setAttribute('data-key', node.key)
  // **A task of the record is the one thing on this screen that can be moved**
  // (GV3.2): `plan` is the record's own mark for it (GV4.1), and a node the
  // stored view drew names no plan and no release box of the record, so neither
  // the drag nor the button is drawn on it. What the drag carries is the key
  // above and never a word of a command line: the entry reads it off this
  // element and the main process is what spells the positional.
  const movable = node.plan !== ''
  if (movable) row.setAttribute('draggable', 'true')
  row.setAttribute('data-source', node.source.ok ? node.source.text : '')
  row.setAttribute('data-state', node.state.ok ? node.state.text : '')
  if (node.kept !== null) row.setAttribute('data-kept', 'true')
  if (node.dangling !== null) row.setAttribute('data-dangling', 'true')
  drawn(row, factory, 'span', node.title, 'graph-scope-title')
  if (node.kept !== null) drawn(row, factory, 'span', node.kept, 'graph-scope-kept')
  if (node.dangling !== null) drawn(row, factory, 'span', node.dangling, 'graph-scope-dangling')
  // The plan's own target, and the mark that says **whose** it is (D2114): the
  // record draws no version of its own on a release, so a number beside a task
  // the record places in no box is the artifact's, and a reader is told so
  // rather than left to match it against a box. The wire carries it for no task
  // inside a box, which is why this mark is drawn where no box answers.
  if (node.version !== null) {
    drawn(row, factory, 'span', node.version, 'graph-scope-version')
    literal(cell(row, factory, 'span', 'graph-scope-version-mark'), GRAPH_SCOPE_FROM_PLAN)
  }
  drawn(row, factory, 'span', node.kind, 'graph-scope-kind')
  if (node.repo.ok && node.repo.text !== '') drawn(row, factory, 'span', node.repo, 'graph-scope-repo')
  if (node.pullRequest !== null) {
    const number = drawn(row, factory, 'span', node.pullRequest, 'graph-scope-pr')
    number.setAttribute('title', GRAPH_PR_NO_LINK_REASON)
  }
  stateWord(row, factory, node.state, 'graph-word')
  for (const need of node.needs) row.append(scopeNeed(factory, picture, node, need))
  if (movable) {
    // **The keyboard's and the screen reader's way into a move.** A drag is a
    // pointer's gesture and nothing else, so the row carries a button that opens
    // the sheet on the list of boxes (design section 4.3): one control, the same
    // sheet and the same fence, and a route to a move that does not need a
    // mouse. It carries the key it is about, exactly as the row above it does.
    const open = literal(cell(row, factory, 'button', MOVE_OPEN_CLASS), MOVE_OPEN_LABEL)
    open.setAttribute('type', 'button')
    open.setAttribute('data-key', node.key)
  }
  return row
}

/**
 * stateWord is a **document's** word for a state, drawn as the text it is and
 * marked with the word it draws.
 *
 * It is `markWord` with the other door into a text slot. `markWord` spells a word
 * of this module's own vocabulary; a document's word is a `Sanitized` value like
 * every other field, and this file's door for one is `drawInto`. A word the
 * sanitizer refused is deliberately **not** marked: there is no word for a rule
 * to colour, and a `data-word` holding the console's `n/a` would be a state the
 * stylesheet painted as if the source had said it.
 */
function stateWord(
  parent: ScreenElement,
  factory: ScreenFactory,
  state: Sanitized,
  ...classes: string[]
): ScreenElement {
  const element = drawn(parent, factory, 'span', state, ...classes)
  if (state.ok) element.setAttribute('data-word', state.text)
  return element
}

// ---------------------------------------------------------------------------
// The screen
// ---------------------------------------------------------------------------

/** GraphScreenDeps is what a screen is built from: where elements come from, the
 * layout client it owns, and the theme it draws in. */
export interface GraphScreenDeps {
  readonly factory: GraphFactory
  readonly client: LayoutClient
  readonly theme: GraphTheme
  /**
   * costWithheld is the gate's answer for the `spend` view
   * (`hidesView(compatibility, 'spend')`, `shared/version.ts`): the plan's
   * estimate carries its cost, and a console that cannot vouch for the CLI's
   * money fields draws no dollar figure.
   *
   * **The caller asks and hands the answer in**, exactly as the Live screen's
   * fourth argument is the answer for the `caps` (`entry.ts`); a screen that
   * asked the gate itself would be a second place the question is answered. It
   * is read once, where the model is built, and the model it produces has no
   * money in it at all (`estimateCostsWithheld`).
   *
   * Absent means **no gate is in front of this drawing** -- a test, a golden, a
   * screen built by hand -- and the plans are drawn as the document carries
   * them, which is what `renderLive`'s `withheld` default does.
   */
  readonly costWithheld?: boolean
}

/**
 * GraphScreen is the screen and the state a person chose.
 *
 * **It owns the layout cache, and with it the decision to lay anything out at
 * all.** `load` and `frame` are the two doors a document comes through: each
 * folds the feed's stages in, builds the model, asks the cache for positions and
 * answers a drawing. A frame that changed no structure asks the same cache the
 * same question and gets the same answer back **without a message to the
 * worker** -- GV2.3a's cache is the mechanism, and `build` below is the only
 * thing that decides when it is asked. `change` is the third door and does not
 * ask at all: a tab, a selection, an open chip and a zoom are this screen's own,
 * none of them is in the structure hash, and `redraw` is a function of what the
 * last read already placed.
 *
 * **A superseded ask draws nothing.** Two reads can be outstanding at once (the
 * poll and the operator's refresh), and the first can answer last: each ask takes
 * a ticket, and an ask whose ticket is no longer the latest answers `null` rather
 * than putting an older picture on the panel.
 */
export class GraphScreen {
  private state: GraphState = GRAPH_INITIAL_STATE
  private document: PlanStatusView | null = null
  /** scope is the coordinator scope's own document, or `null` while no
   * coordinator read has been drawn. **The two documents are held apart** rather
   * than in one field: a redraw is a function of the scope in hand, and the
   * drawing must be answerable from whichever of the two reads answered last --
   * switching back to a scope this console already read never means a blank
   * panel, and never draws one scope's document as the other's. */
  private scope: ScopeModel | null = null
  /** scopeView is the view `scope` was built from, and it is held for the one
   * thing a model cannot answer: a **tab** (GV4.1). The coordinator scope has no
   * engine to ask, so narrowing it is a rebuild of the drawing from the document
   * in hand -- which is why the document is kept beside the model it made. */
  private scopeView: GraphView | null = null
  private runs: readonly string[] = []
  private feed: readonly RunView[] = []
  /** window and pages are the other document this screen can hold (GW3): the
   * `plan status --window` read when the graph's first paint is a window, and the
   * pages expanded from it. `document` above is `null` while they are set, and the
   * two are alternatives rather than layers -- a read answers with one of them. */
  private window: PlanWindowDocument | null = null
  private pages: readonly WindowPage[] = []
  private model: GraphModel | null = null
  private positions: Positions | null = null
  /** laidOut is the shape (`shapeOf`) the positions above were laid out for, or
   * `null` when nothing has been placed. It is what makes a read of an unchanged
   * graph a paint rather than a layout (D3717): `positions` is *the picture's*
   * and only valid for the structure it was asked about. */
  private laidOut: string | null = null
  /** notice is the sentence a **chosen** scope was refused with (T3), drawn
   * inside the drawing under the control that chose it: a read's own refusal
   * belongs where its scope was chosen, not on a screen that would take the
   * control away with it. */
  private notice: string | null = null
  private asked = 0
  private disposed = false
  /** drawnStages is what the last frame said about **this graph's** stages, as
   * one string, so an identical frame is answered without drawing anything. */
  private drawnStages = ''
  private readonly layout: GraphLayout

  constructor(private readonly deps: GraphScreenDeps) {
    this.layout = new GraphLayout(deps.client)
  }

  /** current is the state the last drawing was made with. */
  get current(): GraphState {
    return this.state
  }

  /** lastModel is the model the last drawing was made from, or null before the
   * first read. */
  get lastModel(): GraphModel | null {
    return this.model
  }

  /** planInHand is the plan document the drawing on screen was made from, or
   * `null` when the screen holds none (a refusal took it down). It is what the
   * entry puts in its session cache after a decoration: the merge read's
   * document and the canvas's are the same plan, and a decoration that landed
   * after the merge read must not cache the older of the two. */
  get planInHand(): PlanStatusView | null {
    return this.document
  }

  /** windowInHand is `planInHand`'s twin for the other document (GW3,
   * I-WINDOW): the window the drawing on screen was made from, or `null` when
   * the screen holds none. A console whose first paint was a window holds no
   * plan document and is holding a canvas all the same, so the entry asks both
   * when it decides whether the picture on screen is one to decorate. */
  get windowInHand(): PlanWindowDocument | null {
    return this.window
  }

  /** load takes a plan document, the console's run list and the sentence a
   * refused scope is answered with, and answers the next drawing -- or `null`
   * when a later ask has already superseded this one.
   *
   * It puts the screen on the **plan** scope, which is what a plan document is:
   * `loadScope` is the coordinator's door, and the two are separate methods
   * because each carries the document its own read answered with. The notice
   * defaults to `null` -- a read that was not refused says nothing -- and it is
   * per drawing rather than per screen, so the drawing that follows a refusal
   * without one does not wear the refusal's sentence.
   *
   * **`timer` is the load's stage record** (C-PERF): the entry makes one for the
   * read it is drawing and hands it in, so the `fetch` it measured and this
   * screen's `transform`, `layout` and `render` are one record. Every door here
   * takes one and makes its own when it is not given one. */
  async load(
    document: PlanStatusView,
    runs: readonly string[],
    notice: string | null = null,
    timer: StageTimer = stageTimer('graph'),
  ): Promise<ScreenElement | null> {
    this.state = { ...this.state, scope: GRAPH_SCOPE_PLAN }
    this.document = document
    this.window = null
    this.pages = []
    this.runs = runs
    this.feed = []
    this.drawnStages = ''
    this.notice = notice
    return this.build(timer)
  }

  /**
   * loadWindow takes the window read (`plan status --window`) and answers the
   * drawing it makes (GW3).
   *
   * **It is `load`'s twin for the other document**, and the two are separate
   * doors for the reason `load` and `loadScope` are: each carries the read its own
   * answer came from. What the window has is the plan scope's whole picture -- one
   * column per plan, one "N done" card, one "+N more" per cut point -- and what it
   * has not is everything the chrome is drawn from: the streams, the release boxes
   * and chips, the estimates and the run list. Those are the full document's
   * (C-WINDOW, "What the document does not carry"), and nothing reads it behind
   * this one: above `PLAN_STATUS_WINDOW_CLI_FLOOR` every plan read the entry makes
   * is the window's own or one of its pages, so a drawing made from a window has
   * no stream tab, no release chip and no estimate (I-WINDOW).
   *
   * **A page stays with a window that still carries its plan** (I-WINDOW): the
   * cadence re-reads the window every minute (`GRAPH_REFRESH_MS`) and coming back
   * to the tab redraws it, and both are the same picture with newer figures, so a
   * page the reader opened must not go a minute after their press. A plan the
   * window no longer carries takes its page with it -- a node of a plan that is
   * not on screen is nothing to draw -- which is what this door did with every
   * page before. What a kept page adds is its **nodes**: the figures a card wears
   * are the fresh window's own.
   *
   * The **tab** is deliberately not reset: the window has no streams to narrow to
   * and the model ignores it, and a reader who switches back to the full document
   * finds the stream they had chosen.
   */
  async loadWindow(
    window: PlanWindowDocument,
    notice: string | null = null,
    timer: StageTimer = stageTimer('graph'),
  ): Promise<ScreenElement | null> {
    this.state = { ...this.state, scope: GRAPH_SCOPE_PLAN }
    this.window = window
    // A quiet plan is not one of the window's `plans` entries, and a page read
    // for one is a page of this window all the same (D3709): the fold's own ids
    // are part of what the window carries.
    const carried = new Set([...window.plans.map((plan) => plan.plan), ...(window.quiet?.plans ?? [])])
    this.pages = this.pages.filter((page) => carried.has(page.plan))
    this.document = null
    this.feed = []
    this.drawnStages = ''
    this.notice = notice
    return this.build(timer)
  }

  /**
   * expandRequest is the request that reads the page behind the card `key` names,
   * or `null` when that key is not a card with a page left behind it (GW3).
   *
   * **It answers the contract's own shape and spawns nothing.** This screen draws
   * and the entry reads -- the rule the whole file keeps ("it reads, and it draws,
   * and the entry wires") -- so the entry hands this value to the preload and
   * hands the answer to `loadPage`. The value is the one the model wrote into the
   * card (`GraphNode.expand`), so what the preload is asked is what the contract
   * admits: `planWindowRequestProblem` is the same module's check of it (RW).
   */
  expandRequest(key: string): WindowExpand | null {
    const model = this.model
    if (model === null) return null
    for (const column of model.columns) {
      for (const plan of column.plans) {
        for (const node of plan.nodes) {
          if (nodeKey(plan.id, node.id) === key) return node.expand
        }
      }
    }
    return null
  }

  /**
   * loadPage takes one answer to an `expand` read and answers the drawing it
   * makes, with that page's nodes added (GW3).
   *
   * **It is `decorateMerges`'s shape for the window.** The document is one the
   * screen has already drawn and what it answers is the same picture with more of
   * one plan in it -- so this is `build`'s path and not `redraw`'s, and the layout
   * cache is what makes it free: the expanded plan's column hash changed and every
   * other plan's was reused, which is the acceptance "expanding adds the page's
   * nodes without redrawing the rest".
   *
   * A page for a plan this window does not carry answers the drawing in hand
   * rather than nothing: the ask was about a picture the reader has replaced, and
   * the picture in hand is still the one to draw.
   *
   * **The notice is the caller's, as it is on every door that answers**: a page
   * that answers is a read that answered, so the sentence a refused page read drew
   * over the canvas goes with it (`loadWindow`'s own rule) -- a reader whose second
   * press worked is not shown the sentence of the first.
   */
  async loadPage(
    request: WindowExpand,
    page: PlanWindowDocument,
    notice: string | null = null,
    timer: StageTimer = stageTimer('graph'),
  ): Promise<ScreenElement | null> {
    if (this.window === null) return null
    this.notice = notice
    const answered = page.plans.find((plan) => plan.plan === request.expand)
    if (answered === undefined) return this.redraw()
    this.pages = [...this.pages, { plan: request.expand, node: request.node ?? null, page: answered }]
    return this.build(timer)
  }

  /**
   * loadScope takes one `fugaro graph --json` view and answers the coordinator
   * drawing.
   *
   * **Nothing is laid out and nothing can fail**: the scope has no edges, so
   * there are no positions to ask for, no worker message and no list fallback.
   * The document is turned into the model and the model is drawn, which is why
   * this method has no ticket: there is no await between the ask and the answer
   * for a later ask to slip into.
   *
   * The plan document the screen already held is **kept**: switching back is a
   * redraw of it (the entry's own scope change), and dropping it here would make
   * the way back cost a read.
   *
   * **The scope model built last is handed in with the document**, because the
   * feed is a stream of whole snapshots and this is the only place the read
   * before the one arriving is still in hand: a document that says a source has
   * gone quiet answers with no node for it, and the model is what keeps the last
   * figures those rows held instead of blanking them (`buildScopeModel`). The
   * hand-in is the *previous* model and not a merge into it: the new document's
   * own nodes are the newer statement about every source that answered.
   */
  loadScope(view: GraphView, notice: string | null = null): ScreenElement | null {
    this.state = { ...this.state, scope: GRAPH_SCOPE_ALL }
    this.scopeView = view
    // The tab in hand is handed on, and a stream this document does not carry
    // reads as All inside the model: a filter chosen for a stream the record
    // dropped between two reads must not draw an empty picture.
    this.scope = buildScopeModel(view, this.scope, this.state.tab)
    this.notice = notice
    return this.redraw()
  }

  /**
   * decorate attaches the console's run list to the picture already on screen
   * and answers the drawing it makes.
   *
   * **It is the second half of the read, and it is deliberately not part of
   * `load`.** `runs ls --json` is a read of its own -- several seconds and a
   * quarter of a megabyte for a day of runs on the owner's installation -- and
   * the plan is the graph: a canvas that waited for the run list before drawing
   * anything was a Graph tab that took both reads to answer at all. The list is
   * what a node's door is resolved against (four characters of a run id), so it
   * **decorates** a picture that is already true without it.
   *
   * Nothing is asked of the layout: the run list is not in the structure hash,
   * and the drawing it answers is the same graph with more doors in it. The
   * positions the last `build` answered with are reused as they are, which is
   * what makes this free.
   */
  decorate(runs: readonly string[]): ScreenElement | null {
    this.runs = runs
    return this.redraw()
  }

  /**
   * decorateMerges takes the plain `plan status` document -- the same plan, read
   * with its merge state -- and answers the drawing it makes (IR4 of the
   * console-fixes plan, D3217 as amended).
   *
   * **It is the third read of the same section and the same rule as
   * `decorate`'s.** The document is one this screen has already drawn: `--all`
   * lists the same tasks either way and only the merge state of a task whose run
   * recorded a ready pull request differs -- `done` with the `merge unknown` mark
   * becomes `done`/closed -- so what arrives is a **decoration** of the canvas on
   * screen and never a different graph. The node set is the same, which is why
   * the entry hands this document to a screen that already holds one rather than
   * going back through `load`: nothing about it is a new first paint, the run
   * list and the live feed folded into the drawing in hand stay as they are, and
   * a merged node's card changes colour under the reader's cursor instead of the
   * whole picture being replaced.
   *
   * **The layout is asked, and it is the cache that makes that free.** The mark
   * is part of a node's structure hash -- the drawing is sized by what it writes
   * -- so this is `build`'s path and not `redraw`'s, and the engine answers a
   * document it has already placed without a message to the worker.
   *
   * **`notice` is the sentence the drawing carries afterwards**, `load`'s third
   * argument asked at the decoration instead of at a first paint: a screen whose
   * notice is the merge section's own refusal must not keep it once a read has
   * answered -- the sentence was about a read that did not answer, and the entry
   * hands the scope's own sentence (usually none) back with the document.
   */
  decorateMerges(
    document: PlanStatusView,
    notice: string | null = null,
    timer: StageTimer = stageTimer('graph'),
  ): Promise<ScreenElement | null> {
    this.document = document
    this.window = null
    this.pages = []
    this.notice = notice
    return this.build(timer)
  }

  /**
   * frame takes one live frame's rows: the stages change, the structure does
   * not, and the cache is what makes that free.
   *
   * A frame that says exactly what the last one said answers **nothing**: the
   * poll runs once a second and most frames repeat themselves, and redrawing an
   * identical tree every second would replace the picture a reader is looking at
   * with a copy of it -- losing, among other things, where the focus was. What
   * "says" means is `drawnStages` above: the stages **this graph draws**, not
   * every stage in a frame that is installation-wide.
   */
  async frame(feed: readonly RunView[]): Promise<ScreenElement | null> {
    // A window drawing takes no frame (GW3): a window node carries no stage to
    // take from one (`graph/model.ts`'s `windowNode`), so a frame that changed
    // nothing the drawing shows is answered as it is.
    if (this.document === null) return null
    const key = drawnStages(this.document, feed)
    if (key === this.drawnStages) return null
    this.drawnStages = key
    this.feed = feed
    return this.build()
  }

  /**
   * change applies one state change and answers the drawing it makes, **without
   * asking the layout anything at all**: the view, the selection and the zoom are
   * the screen's own, none of them is in the structure hash, and `redraw` is a
   * function of what the last read already placed.
   *
   * **An open chip is answered here too, and it is the half that is not the whole
   * of the gesture** (D3717): the chip's own state -- which is what the button
   * says and what the list draws -- is this screen's and flips in the frame it
   * was pressed in, and the tasks it reveals are not in the picture the engine
   * was handed (`layoutModel`), so `revealed` below is the ask that places them.
   * A control answered in the frame it happened in, with the work behind it.
   *
   * A **tab** is deliberately not one of them and is not accepted here. Choosing
   * a tab changes which plans the model holds, and with it the graph the engine
   * laid out, so it goes through `narrow` below -- which asks, because it must.
   *
   * A **scope** is not one of them either, and for a stronger reason: a scope is
   * a different *read* and not a different drawing of the same one. Only the
   * entry knows which read a scope means, so `load` and `loadScope` are the two
   * doors that hand this screen a document, and neither is reachable from here.
   */
  change(part: Omit<Partial<GraphState>, 'tab' | 'scope'>): ScreenElement | null {
    this.state = { ...this.state, ...part, zoom: clampZoom(part.zoom ?? this.state.zoom) }
    return this.redraw()
  }

  /**
   * revealed is the layout the chips just opened or shut need: the tasks a chip
   * now shows are placed, and the plan that owns the chip is the only column the
   * engine runs again (D3717).
   *
   * **It is `build` and not `redraw`**, and that is the difference GF4 makes: a
   * shut chip's tasks are not in the picture the engine is handed, so the chip
   * set is part of the structure (`layoutModel`), and a `change` that flipped one
   * left the canvas with no positions for what it reveals. The entry draws that
   * flip in the frame it happened in (`change`) and then draws this: the same
   * picture, with the plan's own box and tasks in it.
   */
  revealed(): Promise<ScreenElement | null> {
    return this.build()
  }

  /** view keeps the pan and zoom a gesture left, and draws nothing. The gesture
   * already wrote the canvas's `viewBox` in place (`moveView`), so a redraw here
   * would rebuild the very tree the gesture kept; what this stores is what the
   * **next** redraw -- a selection, a poll, a tab -- paints the view from, so a
   * gesture is not recentred away by something else's redraw. */
  view(pan: GraphPan, zoom: number): void {
    this.state = { ...this.state, pan, zoom: clampZoom(zoom) }
  }

  /** noticed is the entry's own sentence about the scope in hand -- a scope read
   * that was refused (T3) -- drawn into the drawing it was made from.
   *
   * **Neither document changes and the scope does not move**: the sentence is
   * about a read that did not answer, and the figures on the panel are from the
   * read that did. It answers `null` when there is nothing drawn to put a
   * sentence under, which is how the entry tells "keep this and say so" from "a
   * refusal screen is the only thing left". */
  noticed(sentence: string | null): ScreenElement | null {
    this.notice = sentence
    return this.redraw()
  }

  /** narrow chooses a tab. The graph is a different graph afterwards -- fewer
   * plans, fewer tasks, fewer edges -- so this is a read of the same document
   * rather than a redraw of the same picture, and the cache answers it with a
   * layout of its own.
   *
   * **The coordinator scope answers without asking anything** (GV4.1): its lanes
   * are drawn and not laid out, so a tab is a filter of the document in hand and
   * the model is built again from it. That is the one place the two scopes differ
   * about a tab, and it is a fact about the drawings rather than a choice: there
   * is no engine in this scope to ask, and nothing about it can fail. */
  async narrow(tab: GraphTab): Promise<ScreenElement | null> {
    this.state = { ...this.state, tab }
    if (this.state.scope === GRAPH_SCOPE_ALL) {
      if (this.scopeView === null) return null
      this.scope = buildScopeModel(this.scopeView, this.scope, tab)
      return this.redraw()
    }
    return this.build()
  }

  /** redraw is the drawing the last read of the scope in hand and the current
   * state make. The scope decides which of the two renderers draws it -- and
   * which document it is drawn from -- so a state change (a selection, an open
   * chip, a zoom) reaches whichever drawing is up. */
  redraw(): ScreenElement | null {
    if (this.state.scope === GRAPH_SCOPE_ALL) {
      if (this.scope === null) return null
      return renderScopeGraph(
        this.deps.factory,
        { model: this.scope, state: this.state, notice: this.notice },
        this.deps.theme,
      )
    }
    if (this.model === null) return null
    return renderGraph(
      this.deps.factory,
      { model: this.model, positions: this.positions, state: this.state, runs: this.runs, notice: this.notice },
      this.deps.theme,
    )
  }

  /**
   * forget drops the document the last read drew, and the model and the
   * positions built from it, **keeping the state**: the tab, the drawing, the
   * selection, the open chips and the zoom are the operator's and a re-read
   * draws the same view of a fresh document.
   *
   * **Both scopes go, and the notice with them.** A refusal is a screen with
   * nothing on it, and a coordinator document kept behind the plan scope's card
   * would be a drawing the next visit could make from a read the console has
   * already decided not to trust; the notice is the refused read's own sentence,
   * and a sentence kept past the refusal it describes would be drawn over the
   * next drawing as if that read had been refused too.
   *
   * The entry calls this on every refusal. A refusal is a screen with nothing on
   * it, and the *previous* plan is still in this screen's hands: a live frame --
   * the graph's other input, folded into the document the screen holds -- would
   * draw that older plan again over the refusal, which says the plan is fine when
   * the read that just failed says it is not. The layout cache and the worker are
   * deliberately kept: they hold positions and no document, and the next read
   * lays out the graph it is handed.
   */
  forget(): void {
    this.document = null
    this.window = null
    this.pages = []
    this.scope = null
    this.scopeView = null
    this.model = null
    this.positions = null
    this.laidOut = null
    this.feed = []
    this.drawnStages = ''
    this.notice = null
  }

  /** dispose drops the cache and the worker with it. The graph belongs to one
   * installation's checkout: the entry calls this when the console moves to
   * another one, so a plan of the old installation is never drawn from the new
   * one's positions. */
  dispose(): void {
    this.disposed = true
    this.layout.dispose()
  }

  private async build(timer: StageTimer = stageTimer('graph')): Promise<ScreenElement | null> {
    if (this.disposed) return null
    const began = Date.now()
    const built = this.builtModel()
    if (built === null) return null
    const model = this.deps.costWithheld === true ? estimateCostsWithheld(built) : built
    const laid = layoutModel(model, this.state)
    timer.stage('transform', Date.now() - began)
    const shape = shapeOf(laid)
    const ticket = (this.asked += 1)
    // **The model is in hand before the engine is asked** (D3717, F27). The
    // drawing the last read made is replaced by this one in the frame it
    // arrived in, and the layout's answer only fills in what it placed; setting
    // both after the await is what left the previous screen up for as long as a
    // cold layout took.
    this.model = model
    if (shape === this.laidOut) {
      // **The graph did not change**, so the positions in hand are the ones this
      // picture needs: the engine is asked nothing at all, and the read is a
      // paint (a stage moved, a run list landed, a notice arrived). `layout` is
      // therefore not one of the stages this load reports, which is what the
      // contract means by a cached paint laying nothing out.
      return this.painted(timer)
    }
    const waited = Date.now()
    let positions: Positions = { nodes: [], edges: [] }
    let placed = false
    try {
      positions = await this.layout.positions(laid)
      placed = true
    } catch {
      // A worker that answered something undrawable, or one that failed: the
      // model is still a graph and the list view of it is still true, so the
      // drawing falls back to the list with `GRAPH_NO_CANVAS` rather than to a
      // refusal screen. The canvas is the only thing lost. The shape is **not**
      // recorded as laid out: what is in hand is no layout at all, and the next
      // read of the same graph asks again.
    }
    timer.stage('layout', Date.now() - waited)
    if (ticket !== this.asked || this.disposed) return null
    this.positions = positions
    // What was in hand is no longer a layout of anything once a run has failed,
    // so the shape it was held for must not stay: the next read of that shape
    // would paint with the empty positions above.
    this.laidOut = placed ? shape : null
    return this.painted(timer)
  }

  /** painted answers the drawing for the model and positions in hand, and closes
   * the load's record with the two stages left: the drawing is `render`, and the
   * node count is what the picture draws. */
  private painted(timer: StageTimer): ScreenElement | null {
    const began = Date.now()
    const element = this.redraw()
    timer.stage('render', Date.now() - began)
    const model = this.model
    let nodes = 0
    if (model !== null) {
      for (const column of model.columns) for (const plan of column.plans) nodes += plan.nodes.length
    }
    timer.finish(nodes)
    return element
  }

  /** builtModel is the model the document in hand makes: the plan document's,
   * with the live feed's stages folded in, or -- where the screen holds a window
   * instead (GW3) -- the window's with the pages expanded from it. `null` means
   * the screen holds no document at all: nothing has been read yet, or a refusal
   * took what it held down. */
  private builtModel(): GraphModel | null {
    if (this.window !== null) return buildWindowModel({ window: this.window, pages: this.pages })
    if (this.document === null) return null
    return buildGraphModel({ document: withFeedStages(this.document, this.feed), tab: this.state.tab })
  }
}

/**
 * GraphLayoutClient is the layout client this screen asks for a drawing: the
 * plain client, with one option added to every request.
 *
 * The engine's own room between two layers of tasks is 20 px
 * (`elk.layered.spacing.nodeNodeBetweenLayers`' default), which is less than a
 * release box draws above its topmost task: `boxOf` grows the box upward by
 * GRAPH_PAD + GRAPH_RELEASE_HEAD, and `drawPlan` appends every box before every
 * card, so with the default room the heading is painted into the layer to the
 * left of it and that layer's cards -- drawn later -- cover it. Asking for
 * GRAPH_LAYER_GAP is what keeps the heading in the gap, so it is the request
 * that carries the fix rather than the drawing code: a shorter head would leave
 * the heading under the cards at the same 20 px.
 *
 * The same gap is asked for as the room **within** a layer
 * (`elk.spacing.nodeNode`) as well, and that is the redesign's own need: the
 * direction is left to right, so a layer is a column of stacked cards, and both
 * the heading above a release's topmost task and the band's label above a
 * stream's topmost task are drawn upward into the room between two stacked
 * cards. A heading drawn over the card above it is what the engine's 20 px
 * would give.
 *
 * The room between two components is asked for at the same gap, and for the same
 * reason: the engine's own room there is that same 20 px, and a task no edge
 * joins is a component of its own, so the next release's heading is drawn under
 * the isolated task's card with nothing in the drawing code to tell the two
 * apart.
 */
export class GraphLayoutClient extends LayoutClient {
  override layout(graph: LayoutGraph, request: LayoutRequest = {}): Promise<Positions> {
    return super.layout(graph, {
      ...request,
      layoutOptions: {
        ...request.layoutOptions,
        [GRAPH_LAYER_OPTION]: String(GRAPH_LAYER_GAP),
        [GRAPH_NODE_OPTION]: String(GRAPH_LAYER_GAP),
        [GRAPH_COMPONENT_OPTION]: String(GRAPH_LAYER_GAP),
      },
    })
  }
}

/**
 * graphLayoutClient is the screen's worker, and the only place this console
 * starts one (GV2.2): a classic worker from the served file, same-origin under
 * the unchanged `script-src 'self'`.
 *
 * It is a function rather than a constant because a worker is a process: the
 * entry builds one when the graph is first opened and disposes of it when the
 * console moves to another installation, and a module-level worker would be one
 * this file could not close.
 */
export function graphLayoutClient(): LayoutClient {
  return new GraphLayoutClient(() => new Worker(WORKER_URL) as unknown as WorkerLike)
}

/** graphScreen is the screen the entry mounts: the real cache over the real
 * worker, in the theme the console draws, with the gate's answer for the
 * `spend` view -- asked by the caller, which is the only place the question is
 * answered. */
export function graphScreen(factory: GraphFactory, theme: GraphTheme, costWithheld = false): GraphScreen {
  return new GraphScreen({ factory, client: graphLayoutClient(), theme, costWithheld })
}
