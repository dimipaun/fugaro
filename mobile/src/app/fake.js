// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See mobile/LICENSE.md for the terms.
// A small renderer for the tests of the shell and its pages: what a phone would
// draw, with no device.

/** The components a screen is built from, by name. */
export const PRIMITIVES = Object.freeze(Object.fromEntries(
  ['Image', 'Pressable', 'SafeAreaView', 'ScrollView', 'StatusBar', 'Text', 'TextInput', 'View'].map((name) => [name, Object.freeze({ name })]),
));

/** React's hooks and a tree of what is drawn: components mount, run effects and unmount by their place. */
export function renderer() {
  const mounted = new Map();
  let at = null;
  let asked = 0;
  const hook = (make) => {
    const index = at.next++;
    if (!(index in at.hooks)) at.hooks[index] = make();
    return at.hooks[index];
  };
  const React = {
    createElement: (type, props, ...children) => ({ type, props: { ...props, ...(children.length > 0 && { children: children.length === 1 ? children[0] : children }) } }),
    useState: (first) => {
      const held = hook(() => ({ value: first }));
      return [held.value, (value) => {
        held.value = value;
        asked += 1;
      }];
    },
    useMemo: (make, deps) => {
      const held = hook(() => ({}));
      if (held.deps?.some((dep, i) => dep !== deps[i]) !== false) Object.assign(held, { deps, value: make() });
      return held.value;
    },
    useSyncExternalStore: (subscribe, state) => state(),
    useEffect: (run, deps) => {
      const held = hook(() => ({}));
      if (held.deps !== undefined && held.deps.every((dep, i) => dep === deps[i])) return;
      at.effects.push(() => {
        held.stop?.();
        held.stop = run();
      });
      held.deps = deps;
    },
  };
  return {
    React,
    /** How often a component's own state asked to be drawn again. */
    asked: () => asked,
    /** Draw `root`, a component, and answer every element drawn. */
    draw(root) {
      const seen = new Set();
      const nodes = [];
      const effects = [];
      const walk = (node, path) => {
        if (Array.isArray(node)) node.forEach((one, i) => walk(one, `${path}.${one?.props?.key ?? i}`));
        if (node === null || typeof node !== 'object' || Array.isArray(node)) return;
        if (typeof node.type !== 'function') {
          nodes.push(node);
          walk(node.props.children, `${path}/`);
          return;
        }
        const place = `${path}<${node.type.name} ${node.props.key}>`;
        seen.add(place);
        if (!mounted.has(place)) mounted.set(place, { hooks: [] });
        at = Object.assign(mounted.get(place), { next: 0, effects });
        walk(node.type(node.props), place);
      };
      walk({ type: root, props: {} }, '');
      for (const [place, { hooks }] of mounted) {
        if (seen.has(place)) continue;
        for (const held of hooks) held?.stop?.();
        mounted.delete(place);
      }
      for (const run of effects) run();
      return nodes;
    },
  };
}

const childrenOf = ({ props }) => [props.children].flat(Infinity);

/** The words of what was drawn, in order. */
export const textsOf = (nodes) => nodes.filter(({ type }) => type === PRIMITIVES.Text).flatMap(childrenOf).filter((one) => typeof one === 'string');

/** What a phone draws nothing of, or refuses to draw: a string that is not in a Text. */
export const bareStrings = (nodes) => nodes.filter(({ type }) => type !== PRIMITIVES.Text).flatMap((node) => childrenOf(node).filter((one) => typeof one === 'string' || typeof one === 'number'));
