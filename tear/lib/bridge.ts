// Spawns the Go bridge (tear/bridge) and speaks its line-delimited JSON
// protocol: one request, one reply. The bridge hosts the real Kong code.
import { spawn, type ChildProcessWithoutNullStreams } from "node:child_process";

interface Pending {
  resolve: (value: any) => void;
  reject: (err: Error) => void;
}

export interface BridgeStart {
  bin: string;
  target: string;
  env?: Record<string, string>;
}

export class BridgeProc {
  private readonly child: ChildProcessWithoutNullStreams;
  private readonly pending = new Map<number, Pending>();
  private nextID = 1;
  private buf = "";
  private closed = false;

  constructor(start: BridgeStart) {
    this.child = spawn(start.bin, ["--target", start.target], {
      stdio: ["pipe", "pipe", "inherit"],
      env: { ...process.env, ...start.env },
    });
    this.child.stdout.setEncoding("utf8");
    this.child.stdout.on("data", (chunk: string) => this.onData(chunk));
    this.child.on("error", (err) => this.failAll(err));
    this.child.on("exit", (code, signal) =>
      this.failAll(new Error(`bridge exited (code=${code} signal=${signal})`)),
    );
  }

  static start(bin: string, target: string, env?: Record<string, string>): BridgeProc {
    return new BridgeProc({ bin, target, env });
  }

  private onData(chunk: string): void {
    this.buf += chunk;
    for (;;) {
      const nl = this.buf.indexOf("\n");
      if (nl < 0) return;
      const line = this.buf.slice(0, nl);
      this.buf = this.buf.slice(nl + 1);
      if (line.trim() === "") continue;
      let msg: any;
      try {
        msg = JSON.parse(line);
      } catch {
        continue;
      }
      if (typeof msg.id !== "number") continue;
      const p = this.pending.get(msg.id);
      if (!p) continue;
      this.pending.delete(msg.id);
      if (msg.ok) p.resolve(msg.result);
      else p.reject(new Error(msg.error ?? "bridge error"));
    }
  }

  private failAll(err: Error): void {
    this.closed = true;
    for (const p of this.pending.values()) p.reject(err);
    this.pending.clear();
  }

  request(op: string, action: unknown = {}): Promise<any> {
    if (this.closed) return Promise.reject(new Error("bridge closed"));
    const id = this.nextID++;
    return new Promise((resolve, reject) => {
      this.pending.set(id, { resolve, reject });
      this.child.stdin.write(`${JSON.stringify({ id, op, action })}\n`);
    });
  }

  async close(): Promise<void> {
    if (this.closed) return;
    this.closed = true;
    this.child.stdin.end();
    this.child.kill("SIGKILL");
    this.failAll(new Error("bridge closed"));
  }
}

export function bridgeBin(): string {
  return process.env.KONG_TEAR_BRIDGE ?? `${process.cwd()}/.bin/kong-tear-bridge`;
}
