// FILE-TC-9 from the window side: the window renders exactly the authorized
// volume list the data plane serves and states why an unbound one cannot be
// browsed; it opens a subdirectory, keeps the same volume and path across both
// views, previews a supported file with its attributes, refuses an unsupported
// one with the service's reason and without starting a download, shows a
// cancelled upload while the browsed directory stays without the target file,
// and returns to the parent through the path bar (FILE-AC-6, FILE-C-6,
// FILE-C-1, FILE-C-3, FILE-C-4).

import assert from "node:assert/strict";
import test from "node:test";

import { createFileManager } from "../../../pkg/product/assets/app.js";
import {
  deferred,
  fakeFetch,
  fakeIntervals,
  fakeWindow,
  findByClass,
  settle,
  windowDocument,
} from "../../shell/harness.js";

const consoleOrigin = "https://console.example.test";

// modified is the instant every entry, preview and transfer carries, so the
// rendered labels are compared with one exact instant.
const modified = "2026-04-03T10:15:00Z";

// personal is the bound volume the window browses; notYetBound is the same
// account's volume the control plane has not bound, so the window shows the
// reason instead of a browsable row.
const personal = {
  namespace: "default",
  name: "personal",
  owner: "alice",
  phase: "Bound",
  health: "Healthy",
  canBrowse: true,
};

const notYetBound = {
  namespace: "default",
  name: "not-yet-bound",
  owner: "alice",
  phase: "Pending",
  health: "Unknown",
  canBrowse: false,
  reason: "卷尚未绑定：等待控制面完成绑定",
};

// notesText is the supported file's own text; its UTF-8 length is the size the
// listing and the preview carry.
const notesText = "第一层目录里的说明\nsecond line\n";
const notesSize = new TextEncoder().encode(notesText).length;
const archiveSize = 33;

// chunk is one content request; a two-chunk source lets a case cancel while a
// later part is still in flight.
const chunk = 512 * 1024;

function frameAddress(query = "") {
  return "https://files.example.test/app-assets/kos-filemanager/kos-filemanager/1.0.0/sha256:abc/assets/index.html?" + query;
}

function init(token) {
  return { type: "init", token, theme: "system", capabilities: [], expiresAt: "2026-11-12T15:00:00Z" };
}

function entry(name, kind, size) {
  return { name, kind, size, modifiedAt: modified };
}

// listing is one browse answer the data plane would serve for one directory.
function listing(path, entries) {
  return {
    volume: "default/personal",
    path,
    observedAt: "2026-04-03T10:16:00Z",
    limit: 500,
    total: entries.length,
    truncated: false,
    entries,
  };
}

// uploadAnswer is one transfer snapshot the data plane would serve: the open
// session, a progress read, or a settled session.
function uploadAnswer(fields) {
  return {
    id: "t-1",
    direction: "upload",
    volume: "default/personal",
    path: "docs",
    name: "report.bin",
    target: "docs/report.bin",
    state: "open",
    size: 0,
    received: 0,
    overwrite: false,
    createdAt: "2026-04-03T10:16:00Z",
    updatedAt: "2026-04-03T10:16:00Z",
    ...fields,
  };
}

// start mounts the window against one data-plane answer per route and records
// the files the window hands to the reader's disk.
function start({ answer, routes }) {
  const document = windowDocument();
  const window = fakeWindow(frameAddress("kos-console=" + encodeURIComponent(consoleOrigin) + "&kos-window=w-1"));
  const network = fakeFetch({ "GET /files/window": { status: 200, body: answer }, ...routes });
  const clock = fakeIntervals();
  const saved = [];
  createFileManager({
    document,
    window,
    fetch: network.fetch,
    setInterval: clock.setInterval,
    save: (name, bytes, contentType) => saved.push({ name, bytes: new Uint8Array(bytes), contentType }),
  }).start();
  return { document, window, network, clock, saved };
}

// openWindow delivers the console's init and lets the window read its volumes.
async function openWindow(document, window) {
  window.deliver({ origin: consoleOrigin, source: window.parent, data: init("window-token") });
  await settle();
}

// openVolume is the control one volume renders to open it for browsing.
function openVolume(document) {
  const button = findByClass(document.getElementById("volumes"), "volume-open");
  assert.ok(button, "the volume list offers a way to open a volume");
  return button;
}

// openEntry is the control one listing row renders for its entry name.
function openEntry(document, name) {
  for (const item of document.getElementById("entries").children) {
    const button = findByClass(item, "entry-name");
    if (button && button.dataset.entry === name) return button;
  }
  throw new Error(`no entry named ${name}`);
}

// rowNames are the entry names the listing shows, in row order.
function rowNames(document) {
  return document.getElementById("entries").children.map((item) => {
    const name = findByClass(item, "entry-name");
    return name ? name.textContent : "";
  });
}

// pickFile hands one file to the window the way the picker does: the document's
// own input carries it and the change a browser fires follows.
function pickFile(document, file) {
  const input = document.getElementById("upload-file");
  input.files = [file];
  input.dispatch("change");
}

// bytesOf fills one source buffer with a non-repeating pattern, so a part the
// window sends can be told apart from another.
function bytesOf(size) {
  const bytes = new Uint8Array(size);
  for (let index = 0; index < size; index += 1) bytes[index] = index % 251;
  return bytes;
}

test("尚未绑定的卷在窗口中给出原因，窗口只渲染数据面给出的授权卷", async () => {
  const { document, window, network } = start({
    answer: { view: "list", initialPath: "", volumes: [personal, notYetBound] },
    routes: {},
  });
  await openWindow(document, window);

  const volumes = document.getElementById("volumes");
  assert.deepEqual(
    volumes.children.map((item) => findByClass(item, "volume-name").textContent),
    ["personal", "not-yet-bound"],
    "the window renders exactly the volumes the data plane served",
  );
  assert.match(volumes.textContent, /未绑定/, "the unbound volume names its phase");
  assert.match(volumes.textContent, /卷尚未绑定/, "the unbound volume states why it cannot be browsed");
  assert.equal(volumes.children[1].children.filter((child) => child.className === "volume-reason").length, 1);
  assert.equal(network.calls.length, 1, "rendering the list reads nothing else");
});

test("同一卷内切换列表与图块保留目录路径，预览给出路径与属性", async () => {
  const preview = {
    path: "docs/notes.txt",
    kind: "text",
    contentType: "text/plain; charset=utf-8",
    size: notesSize,
    modifiedAt: modified,
    content: notesText,
    truncated: false,
  };
  const { document, window, network, saved } = start({
    answer: { view: "list", initialPath: "", volumes: [personal] },
    routes: {
      "GET /files/volumes/default/personal/entries": {
        status: 200,
        body: listing("", [entry("docs", "directory", 0)]),
      },
      "GET /files/volumes/default/personal/entries?path=docs": {
        status: 200,
        body: listing("docs", [entry("notes.txt", "file", notesSize), entry("archive.zip", "file", archiveSize)]),
      },
      "GET /files/volumes/default/personal/preview?path=docs%2Fnotes.txt": { status: 200, body: preview },
    },
  });
  await openWindow(document, window);

  openVolume(document).click();
  await settle();
  openEntry(document, "docs").click();
  await settle();

  // The subdirectory is the location the path bar names, and its rows carry
  // the attributes the data plane served.
  assert.equal(document.getElementById("path").textContent, "/docs");
  assert.deepEqual(rowNames(document), ["notes.txt", "archive.zip"]);
  const listingText = document.getElementById("entries").textContent;
  for (const part of ["notes.txt", "文件", `${notesSize} B`, "2026-04-03 10:15 UTC"]) {
    assert.ok(listingText.includes(part), `the directory shows ${part}: ${listingText}`);
  }

  // Switching to the grid is one presentation change for the same volume and
  // the same directory: no read and no lost location.
  const reads = network.calls.length;
  document.getElementById("view-grid").click();
  assert.match(document.getElementById("entries").className, /grid/);
  assert.equal(document.getElementById("view-grid").getAttribute("aria-pressed"), "true");
  assert.equal(document.getElementById("path").textContent, "/docs");
  assert.deepEqual(rowNames(document), ["notes.txt", "archive.zip"]);
  assert.equal(document.getElementById("browser-panel").hidden, false);
  assert.equal(network.calls.length, reads, "switching the view reads nothing");

  // Switching back keeps the same volume and path as well.
  document.getElementById("view-list").click();
  assert.match(document.getElementById("entries").className, /list/);
  assert.equal(document.getElementById("path").textContent, "/docs");
  assert.deepEqual(rowNames(document), ["notes.txt", "archive.zip"]);
  assert.equal(network.calls.length, reads);

  // A supported file previews at the path the listing and the path bar name,
  // with the attributes the window shows beside it.
  openEntry(document, "notes.txt").click();
  await settle();
  assert.equal(network.calls[network.calls.length - 1].url, "/files/volumes/default/personal/preview?path=docs%2Fnotes.txt");
  assert.equal(document.getElementById("preview-panel").hidden, false);
  assert.equal(document.getElementById("preview-text").textContent, notesText);
  const meta = document.getElementById("preview-meta").textContent;
  for (const part of ["docs/notes.txt", "text/plain; charset=utf-8", `${notesSize} B`, "2026-04-03 10:15 UTC"]) {
    assert.ok(meta.includes(part), `the preview states ${part}: ${meta}`);
  }
  assert.equal(document.getElementById("path").textContent, "/docs");

  // The narrow surface keeps the location and the way back beside the preview.
  assert.equal(document.getElementById("path").hidden, false);
  assert.equal(document.getElementById("root").hidden, false);
  assert.equal(document.getElementById("back").hidden, false);
  assert.equal(saved.length, 0, "previewing does not save a file");
  assert.ok(
    network.calls.every((call) => !call.url.includes("/download")),
    "previewing an entry never starts a download",
  );
});

test("不支持预览的文件给出原因与属性，不自动下载", async () => {
  const { document, window, network, saved } = start({
    answer: { view: "grid", initialPath: "", volumes: [personal] },
    routes: {
      "GET /files/volumes/default/personal/entries": {
        status: 200,
        body: listing("", [entry("docs", "directory", 0)]),
      },
      "GET /files/volumes/default/personal/entries?path=docs": {
        status: 200,
        body: listing("docs", [entry("notes.txt", "file", notesSize), entry("archive.zip", "file", archiveSize)]),
      },
      "GET /files/volumes/default/personal/preview?path=docs%2Farchive.zip": {
        status: 415,
        body: { error: { code: "preview_unsupported", message: "archive.zip 不支持预览：仅支持文本与图片" } },
      },
    },
  });
  await openWindow(document, window);

  openVolume(document).click();
  await settle();
  openEntry(document, "docs").click();
  await settle();
  assert.equal(document.getElementById("path").textContent, "/docs");

  openEntry(document, "archive.zip").click();
  await settle();

  // The refusal is the data plane's own reason, and the entry keeps the
  // attributes the reader needs to identify it.
  const status = document.getElementById("status");
  assert.ok(status.textContent.includes("archive.zip"), `the reason names the file: ${status.textContent}`);
  assert.ok(status.textContent.includes("仅支持文本与图片"), `the reason names the supported types: ${status.textContent}`);
  assert.ok(status.classList.contains("blocked"), "the refusal is reported as blocked");
  assert.equal(document.getElementById("preview-panel").hidden, true, "an unsupported file leaves no blank preview");
  const rows = document.getElementById("entries").textContent;
  for (const part of ["archive.zip", "文件", `${archiveSize} B`, "2026-04-03 10:15 UTC"]) {
    assert.ok(rows.includes(part), `the refused entry keeps ${part}: ${rows}`);
  }
  assert.equal(document.getElementById("preview-text").textContent, "");

  // Nothing was downloaded or saved in place of the refused preview.
  assert.equal(saved.length, 0);
  assert.ok(
    network.calls.every((call) => !call.url.includes("/download")),
    "the window starts no download for an unsupported preview",
  );
});

test("取消上传后传输显示已取消，目录里没有目标文件", async () => {
  const bytes = bytesOf(chunk + 1024);
  const hold = deferred();
  let puts = 0;
  const { document, window, network } = start({
    answer: { view: "list", initialPath: "", volumes: [personal] },
    routes: {
      "GET /files/volumes/default/personal/entries": {
        status: 200,
        body: listing("", [entry("docs", "directory", 0)]),
      },
      "GET /files/volumes/default/personal/entries?path=docs": {
        status: 200,
        body: listing("docs", [entry("notes.txt", "file", notesSize), entry("archive.zip", "file", archiveSize)]),
      },
      "POST /files/volumes/default/personal/transfers": {
        status: 201,
        body: uploadAnswer({ size: bytes.length }),
      },
      "PUT /files/volumes/default/personal/transfers/t-1/content": (call) => {
        puts += 1;
        if (puts === 1) {
          return { status: 202, body: uploadAnswer({ size: bytes.length, received: chunk }) };
        }
        return hold.promise.then(() => ({ status: 202, body: uploadAnswer({ size: bytes.length, received: bytes.length }) }));
      },
      "GET /files/volumes/default/personal/transfers/t-1": {
        status: 200,
        body: uploadAnswer({ size: bytes.length, received: chunk }),
      },
      "DELETE /files/volumes/default/personal/transfers/t-1": {
        status: 200,
        body: uploadAnswer({ size: bytes.length, received: chunk, state: "cancelled" }),
      },
    },
  });
  await openWindow(document, window);

  openVolume(document).click();
  await settle();
  openEntry(document, "docs").click();
  await settle();
  assert.equal(document.getElementById("path").textContent, "/docs");

  pickFile(document, new File([bytes], "report.bin", { type: "application/octet-stream" }));
  await settle();

  // The session is opened for the browsed subdirectory, and the service's own
  // progress is on screen while the next part is in flight.
  const opened = network.calls.find((call) => call.method === "POST");
  assert.equal(opened.url, "/files/volumes/default/personal/transfers");
  assert.deepEqual(JSON.parse(opened.body), { path: "docs", name: "report.bin", size: bytes.length, overwrite: false });
  assert.equal(document.getElementById("transfer-state").textContent, "上传中");
  assert.equal(document.getElementById("transfer-progress").max, bytes.length);
  assert.equal(document.getElementById("transfer-progress").value, chunk);
  assert.equal(document.getElementById("transfer-name").textContent, "上传 report.bin");
  assert.equal(document.getElementById("transfer-cancel").hidden, false);
  assert.equal(document.getElementById("path").textContent, "/docs");
  assert.equal(document.getElementById("root").hidden, false);

  document.getElementById("transfer-cancel").click();
  await settle();

  // The cancellation travels as DELETE; the surface shows the settled state,
  // and the directory is read again so no target row is invented.
  const cancelled = network.calls.find((call) => call.method === "DELETE");
  assert.equal(cancelled.url, "/files/volumes/default/personal/transfers/t-1");
  assert.equal(document.getElementById("transfer-state").textContent, "已取消");
  assert.equal(document.getElementById("transfer-cancel").hidden, true);
  assert.equal(document.getElementById("transfer-dismiss").hidden, false);
  assert.equal(document.getElementById("transfer-progress").value, chunk);
  assert.match(document.getElementById("status").textContent, /已取消上传：report\.bin/);
  assert.doesNotMatch(document.getElementById("entries").textContent, /report\.bin/);
  assert.deepEqual(rowNames(document), ["notes.txt", "archive.zip"]);
  assert.equal(document.getElementById("path").textContent, "/docs");

  // The part that was already in flight does not bring a chunk after it.
  hold.resolve();
  await settle();
  assert.equal(puts, 2, "no part follows the cancellation");
  assert.equal(network.calls.filter((call) => call.method === "PUT").length, 2);
  assert.doesNotMatch(document.getElementById("entries").textContent, /report\.bin/);
});

test("从子目录经路径栏返回上级，卷与根目录内容保持", async () => {
  const { document, window, network } = start({
    answer: { view: "list", initialPath: "", volumes: [personal] },
    routes: {
      "GET /files/volumes/default/personal/entries": {
        status: 200,
        body: listing("", [entry("docs", "directory", 0), entry("alpha.txt", "file", 5)]),
      },
      "GET /files/volumes/default/personal/entries?path=docs": {
        status: 200,
        body: listing("docs", [entry("notes.txt", "file", notesSize)]),
      },
    },
  });
  await openWindow(document, window);

  openVolume(document).click();
  await settle();
  assert.deepEqual(rowNames(document), ["docs", "alpha.txt"]);

  openEntry(document, "docs").click();
  await settle();
  assert.equal(document.getElementById("path").textContent, "/docs");
  assert.deepEqual(rowNames(document), ["notes.txt"]);

  // The path bar names the location and offers the way back to the parent; the
  // return re-reads the parent directory of the same volume.
  const back = document.getElementById("root");
  assert.equal(back.hidden, false);
  back.click();
  await settle();

  assert.equal(document.getElementById("path").textContent, "卷根");
  assert.deepEqual(rowNames(document), ["docs", "alpha.txt"]);
  assert.equal(document.getElementById("entries-count").textContent, "2 项");
  assert.equal(document.getElementById("browser-panel").hidden, false);
  assert.equal(network.calls.filter((call) => call.url === "/files/window").length, 1, "the volume stays open");
  const last = network.calls[network.calls.length - 1];
  assert.equal(last.method, "GET");
  assert.equal(last.url, "/files/volumes/default/personal/entries");
});
