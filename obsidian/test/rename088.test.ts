import { describe, it, expect, beforeEach } from "vitest";
import { HubClient } from "../src/hubclient";
import {
  SyncEngine,
  type State,
  type SyncEngineOptions,
} from "../src/engine";
import { FakeHub, FakeVaultIO, nodeSha256 } from "./fakes";

describe("088-C phone case-only rename", () => {
  let fakeVault: FakeVaultIO;
  let fakeHub: FakeHub;
  let hubClient: HubClient;
  let state: State;
  let notices: string[];
  let statuses: string[];

  const DEVICE_ID = "01234567-89ab-cdef-0123-456789abcdef";
  const DEVICE_NAME = "phone";

  function setup(vaultOpts?: { caseInsensitive?: boolean }): void {
    fakeVault = new FakeVaultIO(vaultOpts);
    fakeHub = new FakeHub();
    notices = [];
    statuses = [];

    hubClient = new HubClient({
      baseUrl: "http://localhost",
      deviceId: DEVICE_ID,
      deviceName: DEVICE_NAME,
      request: fakeHub.requestHandler,
    });

    state = {
      head: fakeHub.head,
      files: {},
      queue: [],
      deviceId: DEVICE_ID,
    };
  }

  function createEngine(customOptions: Partial<SyncEngineOptions> = {}): SyncEngine {
    return new SyncEngine({
      vault: fakeVault,
      client: hubClient,
      state,
      onNotice: (n: string) => notices.push(n),
      onStatusChange: (s: string) => statuses.push(s),
      saveState: async (s: State) => {
        state = { ...s, files: { ...s.files }, queue: [...s.queue] };
      },
      pluginVersion: "0.2.0",
      ...customOptions,
    });
  }

  function fileWriteOpsSince(startIdx: number): Array<{ method: string; path: string }> {
    return fakeHub.requests
      .slice(startIdx)
      .filter((r) => {
        const m = (r.method || "GET").toUpperCase();
        return (m === "PUT" || m === "DELETE") && r.url.includes("/v1/file");
      })
      .map((r) => {
        const urlObj = new URL(r.url, "http://localhost");
        return {
          method: (r.method || "GET").toUpperCase(),
          path: urlObj.searchParams.get("path") || "",
        };
      });
  }

  beforeEach(() => {
    setup();
  });

  it("C1 case-only rename on a case-insensitive fake vault + fake hub", async () => {
    setup({ caseInsensitive: true });
    fakeHub.enforceCaseCollision = true;

    const bytes = new TextEncoder().encode("# Important note\nDo not lose me.\n");
    const sha = nodeSha256(bytes);

    fakeHub.setFile("notes/Foo.md", bytes);
    fakeVault.files.set("notes/Foo.md", new Uint8Array(bytes));
    state.files["notes/Foo.md"] = sha;
    state.head = fakeHub.head;

    const engine = createEngine();

    // User renames notes/Foo.md -> notes/foo.md on the phone
    fakeVault.files.delete("notes/Foo.md");
    fakeVault.files.set("notes/foo.md", new Uint8Array(bytes));
    engine.queueRename("notes/Foo.md", "notes/foo.md");

    const reqBefore = fakeHub.requests.length;
    await engine.flush();

    // DELETE old must precede PUT new
    expect(fileWriteOpsSince(reqBefore)).toEqual([
      { method: "DELETE", path: "notes/Foo.md" },
      { method: "PUT", path: "notes/foo.md" },
    ]);

    // Hub has notes/foo.md with the bytes, and no notes/Foo.md
    expect(fakeHub.files.has("notes/Foo.md")).toBe(false);
    expect(fakeHub.files.has("notes/foo.md")).toBe(true);
    expect(nodeSha256(fakeHub.files.get("notes/foo.md")!)).toBe(sha);

    // Phone vault has notes/foo.md intact
    expect(await fakeVault.list()).toEqual(["notes/foo.md"]);
    const localBytes = await fakeVault.read("notes/foo.md");
    expect(localBytes).not.toBeNull();
    expect(nodeSha256(localBytes!)).toBe(sha);

    // state.files has notes/foo.md, not notes/Foo.md
    expect(state.files["notes/foo.md"]).toBe(sha);
    expect(state.files["notes/Foo.md"]).toBeUndefined();
    expect(state.queue.length).toBe(0);
  });

  it("C2 normal rename a.md -> b.md sends PUT then DELETE", async () => {
    const bytes = new TextEncoder().encode("normal rename content");
    const sha = nodeSha256(bytes);

    fakeHub.setFile("notes/a.md", bytes);
    fakeVault.files.set("notes/b.md", new Uint8Array(bytes));
    state.files["notes/a.md"] = sha;
    state.head = fakeHub.head;

    const engine = createEngine();
    engine.queueRename("notes/a.md", "notes/b.md");

    const reqBefore = fakeHub.requests.length;
    await engine.flush();

    expect(fileWriteOpsSince(reqBefore)).toEqual([
      { method: "PUT", path: "notes/b.md" },
      { method: "DELETE", path: "notes/a.md" },
    ]);

    expect(fakeHub.files.has("notes/a.md")).toBe(false);
    expect(fakeHub.files.has("notes/b.md")).toBe(true);
    expect(nodeSha256(fakeHub.files.get("notes/b.md")!)).toBe(sha);
    expect(state.files["notes/b.md"]).toBe(sha);
    expect(state.files["notes/a.md"]).toBeUndefined();
  });

  it("C3 rename whose put is refused (case_collision) does not send del and keeps old file", async () => {
    fakeHub.enforceCaseCollision = true;

    const bytesA = new TextEncoder().encode("note A content");
    const shaA = nodeSha256(bytesA);
    const bytesOther = new TextEncoder().encode("existing other content");

    fakeHub.setFile("notes/a.md", bytesA);
    fakeHub.setFile("notes/other.md", bytesOther);
    fakeVault.files.set("notes/a.md", new Uint8Array(bytesA));
    fakeVault.files.set("notes/other.md", new Uint8Array(bytesOther));
    state.files["notes/a.md"] = shaA;
    state.files["notes/other.md"] = nodeSha256(bytesOther);
    state.head = fakeHub.head;

    const engine = createEngine();

    // User renames notes/a.md -> notes/Other.md, which collides with notes/other.md on hub
    fakeVault.files.delete("notes/a.md");
    fakeVault.files.set("notes/Other.md", new Uint8Array(bytesA));
    engine.queueRename("notes/a.md", "notes/Other.md");

    const reqBefore = fakeHub.requests.length;
    await engine.flush();

    // PUT was attempted and refused; DELETE must NOT be sent
    expect(fileWriteOpsSince(reqBefore)).toEqual([
      { method: "PUT", path: "notes/Other.md" },
    ]);

    // Hub still keeps notes/a.md and does not have notes/Other.md
    expect(fakeHub.files.has("notes/a.md")).toBe(true);
    expect(nodeSha256(fakeHub.files.get("notes/a.md")!)).toBe(shaA);
    expect(fakeHub.files.has("notes/Other.md")).toBe(false);

    // state.files[old] stays recorded; queue drained; notice matches
    expect(state.files["notes/a.md"]).toBe(shaA);
    expect(state.queue.length).toBe(0);
    expect(notices).toContain("notes/Other.md: case_collision; the hub keeps notes/a.md");
  });

  it("C3-flush refused rename put drops paired del when queue ops carry renameFrom/renameTo", async () => {
    fakeHub.enforceCaseCollision = true;

    // Subcase 1: hub refuses PUT with case_collision
    const bytesA = new TextEncoder().encode("note A content");
    const shaA = nodeSha256(bytesA);
    const bytesOther = new TextEncoder().encode("existing other content");

    fakeHub.setFile("notes/a.md", bytesA);
    fakeHub.setFile("notes/other.md", bytesOther);
    fakeVault.files.set("notes/Other.md", new Uint8Array(bytesA));
    fakeVault.files.set("notes/other.md", new Uint8Array(bytesOther));
    state.files["notes/a.md"] = shaA;
    state.files["notes/other.md"] = nodeSha256(bytesOther);
    state.head = fakeHub.head;

    state.queue = [
      { type: "put", path: "notes/Other.md", base: "new", renameFrom: "notes/a.md" },
      { type: "del", path: "notes/a.md", base: shaA, renameTo: "notes/Other.md" },
    ];

    const engine = createEngine();
    const reqBefore = fakeHub.requests.length;
    await engine.flush();

    expect(fileWriteOpsSince(reqBefore)).toEqual([
      { method: "PUT", path: "notes/Other.md" },
    ]);
    expect(fakeHub.files.has("notes/a.md")).toBe(true);
    expect(state.files["notes/a.md"]).toBe(shaA);
    expect(state.queue.length).toBe(0);
    expect(notices).toContain("notes/Other.md: case_collision; the hub keeps notes/a.md");

    // Subcase 2: inline client-side too_large refusal
    const smallBytes = new TextEncoder().encode("small content");
    const shaSmall = nodeSha256(smallBytes);
    const hugeBytes = new Uint8Array((20 << 20) + 1024);

    fakeHub.setFile("notes/small.md", smallBytes);
    fakeVault.files.set("notes/huge.md", hugeBytes);
    state.files["notes/small.md"] = shaSmall;
    state.head = fakeHub.head;

    engine.options.state.queue.push(
      { type: "put", path: "notes/huge.md", base: "new", renameFrom: "notes/small.md" },
      { type: "del", path: "notes/small.md", base: shaSmall, renameTo: "notes/huge.md" }
    );

    notices.length = 0;
    const reqBeforeHuge = fakeHub.requests.length;
    await engine.flush();

    expect(fileWriteOpsSince(reqBeforeHuge)).toEqual([]);
    expect(fakeHub.files.has("notes/small.md")).toBe(true);
    expect(state.files["notes/small.md"]).toBe(shaSmall);
    expect(state.queue.length).toBe(0);
    expect(notices).toContain("notes/huge.md: too_large; the hub keeps notes/small.md");
  });

  it("C4 pull guard skips hub delete when only a case variant exists on a case-insensitive vault", async () => {
    setup({ caseInsensitive: true });

    const bytesFoo = new TextEncoder().encode("foo content");
    const shaFoo = nodeSha256(bytesFoo);
    const bytesBar = new TextEncoder().encode("bar original");
    const shaBar = nodeSha256(bytesBar);
    const bytesBarLocal = new TextEncoder().encode("bar modified locally");

    fakeHub.setFile("notes/Foo.md", bytesFoo);
    fakeHub.setFile("notes/Bar.md", bytesBar);
    state.head = fakeHub.head;

    // Phone vault has only lowercase variants
    fakeVault.files.set("notes/foo.md", new Uint8Array(bytesFoo));
    fakeVault.files.set("notes/bar.md", new Uint8Array(bytesBarLocal));
    // Recorded shas for the old uppercase paths:
    // Foo matches local bytes (without guard, pull would remove foo.md);
    // Bar differs from local bytes (without guard, pull would upload Bar.md).
    state.files["notes/Foo.md"] = shaFoo;
    state.files["notes/Bar.md"] = shaBar;

    // Hub deletes both uppercase paths
    fakeHub.deleteFileDirect("notes/Foo.md");
    fakeHub.deleteFileDirect("notes/Bar.md");

    const readPaths: string[] = [];
    const origRead = fakeVault.read.bind(fakeVault);
    fakeVault.read = async (p: string) => {
      readPaths.push(p);
      return origRead(p);
    };
    fakeVault.listCallCount = 0;

    const engine = createEngine();
    const reqBefore = fakeHub.requests.length;
    await engine.flush();

    // No upload, no remove, no read of the deleted case-variant paths
    expect(fileWriteOpsSince(reqBefore)).toEqual([]);
    expect(readPaths).not.toContain("notes/Foo.md");
    expect(readPaths).not.toContain("notes/Bar.md");

    // list() called at most once per pull
    expect(fakeVault.listCallCount).toBeLessThanOrEqual(1);

    // Local case-variant files remain intact
    expect(fakeVault.files.has("notes/foo.md")).toBe(true);
    expect(nodeSha256(fakeVault.files.get("notes/foo.md")!)).toBe(shaFoo);
    expect(fakeVault.files.has("notes/bar.md")).toBe(true);
    expect(nodeSha256(fakeVault.files.get("notes/bar.md")!)).toBe(nodeSha256(bytesBarLocal));

    // Hub did not get Foo.md or Bar.md uploaded back
    expect(fakeHub.files.has("notes/Foo.md")).toBe(false);
    expect(fakeHub.files.has("notes/Bar.md")).toBe(false);

    // Recorded uppercase entries removed from state.files
    expect(state.files["notes/Foo.md"]).toBeUndefined();
    expect(state.files["notes/Bar.md"]).toBeUndefined();
  });

  it("C5 persisted queue without renameFrom/renameTo still flushes", async () => {
    const oldBytes = new TextEncoder().encode("old persisted content");
    const oldSha = nodeSha256(oldBytes);
    const newBytes = new TextEncoder().encode("new persisted content");
    const newSha = nodeSha256(newBytes);

    fakeHub.setFile("notes/legacy-old.md", oldBytes);
    fakeVault.files.set("notes/legacy-new.md", new Uint8Array(newBytes));
    state.files["notes/legacy-old.md"] = oldSha;
    state.head = fakeHub.head;

    // Queue persisted from plugin 0.1.0 (no renameFrom / renameTo fields)
    state.queue = [
      { type: "put", path: "notes/legacy-new.md", base: "new" },
      { type: "del", path: "notes/legacy-old.md", base: oldSha },
    ];

    const engine = createEngine();
    await engine.flush();

    expect(fakeHub.files.has("notes/legacy-new.md")).toBe(true);
    expect(nodeSha256(fakeHub.files.get("notes/legacy-new.md")!)).toBe(newSha);
    expect(fakeHub.files.has("notes/legacy-old.md")).toBe(false);
    expect(state.files["notes/legacy-new.md"]).toBe(newSha);
    expect(state.files["notes/legacy-old.md"]).toBeUndefined();
    expect(state.queue.length).toBe(0);
  });

  it("C3b normal rename a.md -> B.md refused with case_collision skips del and clears renamePairs", async () => {
    fakeHub.enforceCaseCollision = true;

    const bytesA = new TextEncoder().encode("note a content");
    const shaA = nodeSha256(bytesA);
    const bytesB = new TextEncoder().encode("existing b content");
    const shaB = nodeSha256(bytesB);

    fakeHub.setFile("notes/a.md", bytesA);
    fakeHub.setFile("notes/b.md", bytesB);
    fakeVault.files.set("notes/a.md", new Uint8Array(bytesA));
    fakeVault.files.set("notes/b.md", new Uint8Array(bytesB));
    state.files["notes/a.md"] = shaA;
    state.files["notes/b.md"] = shaB;
    state.head = fakeHub.head;

    const engine = createEngine();

    // User renames notes/a.md -> notes/B.md, colliding with notes/b.md on hub
    fakeVault.files.delete("notes/a.md");
    fakeVault.files.set("notes/B.md", new Uint8Array(bytesA));
    engine.queueRename("notes/a.md", "notes/B.md");

    // Queue ops keep P9 shape; pairing is stored in state.renamePairs
    expect(state.queue).toEqual([
      { type: "put", path: "notes/B.md", base: "new" },
      { type: "del", path: "notes/a.md", base: shaA },
    ]);
    expect(state.renamePairs).toEqual({
      "notes/B.md": "notes/a.md",
    });

    const reqBefore = fakeHub.requests.length;
    await engine.flush();

    // PUT was attempted and refused; DELETE must NOT be sent
    expect(fileWriteOpsSince(reqBefore)).toEqual([
      { method: "PUT", path: "notes/B.md" },
    ]);

    // Hub still keeps notes/a.md and does not have notes/B.md
    expect(fakeHub.files.has("notes/a.md")).toBe(true);
    expect(nodeSha256(fakeHub.files.get("notes/a.md")!)).toBe(shaA);
    expect(fakeHub.files.has("notes/B.md")).toBe(false);

    // state.files[old] stays recorded; queue drained; notice matches; renamePairs empty
    expect(state.files["notes/a.md"]).toBe(shaA);
    expect(state.queue.length).toBe(0);
    expect(notices).toContain("notes/B.md: case_collision; the hub keeps notes/a.md");
    expect(state.renamePairs).toEqual({});
  });

  it("C3c normal rename that succeeds clears renamePairs and leaves hub with new path only", async () => {
    const bytes = new TextEncoder().encode("successful normal rename");
    const sha = nodeSha256(bytes);

    fakeHub.setFile("notes/a.md", bytes);
    fakeVault.files.set("notes/b.md", new Uint8Array(bytes));
    state.files["notes/a.md"] = sha;
    state.head = fakeHub.head;

    const engine = createEngine();
    engine.queueRename("notes/a.md", "notes/b.md");

    expect(state.renamePairs).toEqual({
      "notes/b.md": "notes/a.md",
    });

    await engine.flush();

    expect(fakeHub.files.has("notes/a.md")).toBe(false);
    expect(fakeHub.files.has("notes/b.md")).toBe(true);
    expect(nodeSha256(fakeHub.files.get("notes/b.md")!)).toBe(sha);
    expect(state.files["notes/b.md"]).toBe(sha);
    expect(state.files["notes/a.md"]).toBeUndefined();
    expect(state.queue.length).toBe(0);
    expect(state.renamePairs).toEqual({});

    // Case-only rename must NOT write renamePairs
    engine.queueRename("notes/b.md", "notes/B.md");
    expect(state.renamePairs).toEqual({});
    engine.options.state.queue = [];

    // A del of O that runs or is dropped removes every key whose value is O
    const orphanBytes = new TextEncoder().encode("orphan old");
    const orphanSha = nodeSha256(orphanBytes);
    fakeHub.setFile("notes/old-run.md", orphanBytes);
    engine.options.state.files["notes/old-run.md"] = orphanSha;
    engine.options.state.head = fakeHub.head;
    engine.options.state.renamePairs = {
      "notes/stale-1.md": "notes/old-run.md",
      "notes/stale-2.md": "notes/old-drop.md",
    };
    engine.options.state.queue.push(
      { type: "del", path: "notes/old-run.md", base: orphanSha },
      { type: "del", path: "notes/old-drop.md", base: "deadbeef" }
    );
    // Force hub to refuse notes/old-drop.md with bad_request so the drop path runs too
    const origHandler = fakeHub.requestHandler;
    hubClient.options.request = async (param) => {
      if (param.method === "DELETE" && param.url.includes("old-drop.md")) {
        const body = JSON.stringify({ error: { code: "bad_request", message: "bad" } });
        return {
          status: 400,
          headers: { "content-type": "application/json" },
          arrayBuffer: new TextEncoder().encode(body).buffer,
          text: body,
        };
      }
      return origHandler(param);
    };

    await engine.flush();
    expect(state.renamePairs).toEqual({});
  });

  it("C5b persisted state without renamePairs flushes a normal rename", async () => {
    const bytes = new TextEncoder().encode("persisted state without renamePairs");
    const sha = nodeSha256(bytes);

    fakeHub.setFile("notes/old-v1.md", bytes);
    fakeVault.files.set("notes/new-v1.md", new Uint8Array(bytes));
    state.files["notes/old-v1.md"] = sha;
    state.head = fakeHub.head;
    state.queue = [
      { type: "put", path: "notes/new-v1.md", base: "new" },
      { type: "del", path: "notes/old-v1.md", base: sha },
    ];
    expect("renamePairs" in state).toBe(false);

    const engine = createEngine();
    await engine.flush();

    expect(fakeHub.files.has("notes/old-v1.md")).toBe(false);
    expect(fakeHub.files.has("notes/new-v1.md")).toBe(true);
    expect(nodeSha256(fakeHub.files.get("notes/new-v1.md")!)).toBe(sha);
    expect(state.files["notes/new-v1.md"]).toBe(sha);
    expect(state.files["notes/old-v1.md"]).toBeUndefined();
    expect(state.queue.length).toBe(0);
    expect("renamePairs" in state).toBe(false);

    // Subsequent normal rename on the upgraded state initializes and clears renamePairs
    fakeVault.files.delete("notes/new-v1.md");
    fakeVault.files.set("notes/new-v2.md", new Uint8Array(bytes));
    engine.queueRename("notes/new-v1.md", "notes/new-v2.md");
    expect(state.renamePairs).toEqual({
      "notes/new-v2.md": "notes/new-v1.md",
    });

    await engine.flush();

    expect(fakeHub.files.has("notes/new-v1.md")).toBe(false);
    expect(fakeHub.files.has("notes/new-v2.md")).toBe(true);
    expect(state.files["notes/new-v2.md"]).toBe(sha);
    expect(state.files["notes/new-v1.md"]).toBeUndefined();
    expect(state.queue.length).toBe(0);
    expect(state.renamePairs).toEqual({});
  });
});
