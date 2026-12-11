import { choice, expect, host, test } from "@anomaly/tear/mbt";

type Act = { op: "inc" };
interface Snap {
  n: number;
}

const counter = host<{ n: number }, Act, number, Snap>({
  open: () => ({ n: 0 }),
  act: (app) => ++app.n,
  observe: (app) => ({ n: app.n }),
});

export default test<Act, { expected: number }, { counter: typeof counter }>({
  id: "smoke-counter",
  maxSteps: 6,
  hosts: { counter },
  state: () => ({ expected: 0 }),
  choices() {
    return [choice<Act>({ op: "inc" })];
  },
  act(w) {
    w.state.expected += 1;
    w.hosts.counter.send({ op: "inc" });
  },
  check(w) {
    expect(w.snapshots.counter.n, "count").toEqual(w.state.expected);
  },
});
