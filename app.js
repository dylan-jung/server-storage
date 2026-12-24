const express = require("express");
const fs = require("fs");
const fsp = fs.promises;
const path = require("path");
const crypto = require("crypto");
const multer = require("multer");

// ---- Config (all optional) ----
const PORT = process.env.PORT || 80;
const DATA_DIR = path.resolve(
  process.env.DATA_DIR || path.join(__dirname, "public", "data")
);
// When set, every write (upload / delete / rename / markdown save) needs a login.
const ADMIN_PASSWORD = process.env.ADMIN_PASSWORD || "";
// 0 = unlimited
const MAX_UPLOAD_MB = Number(process.env.MAX_UPLOAD_MB) || 0;

fs.mkdirSync(DATA_DIR, { recursive: true });

const app = express();
app.disable("x-powered-by");

app.use((req, res, next) => {
  res.header("Access-Control-Allow-Origin", "*");
  res.header("Access-Control-Allow-Methods", "GET,POST,PUT,PATCH,DELETE,OPTIONS");
  res.header("Access-Control-Allow-Headers", "Content-Type, Authorization");
  if (req.method === "OPTIONS") {
    return res.sendStatus(200);
  }
  next();
});

app.use(express.json({ limit: "10mb" }));
app.use(express.urlencoded({ extended: true }));

// ---- Name / path helpers ----
const MD_EXT = /\.(md|markdown)$/i;
// Types a browser would render as an active document on our origin.
const ACTIVE_EXT = /\.(html?|xhtml|shtml|svg|xml|mht|mhtml)$/i;
const TMP_PREFIX = ".upload-";

// A valid name is a plain, visible file name: no separators, no control
// characters, no leading dot (dotfiles are reserved for temp files).
function isValidName(name) {
  if (typeof name !== "string") return false;
  if (!name || name !== name.trim()) return false;
  if (name.startsWith(".")) return false;
  if (/[\/\\\x00-\x1f\x7f]/.test(name)) return false;
  if (name !== path.basename(name)) return false;
  if (Buffer.byteLength(name, "utf8") > 255) return false;
  return true;
}

function resolveName(name) {
  if (!isValidName(name)) return null;
  const filePath = path.join(DATA_DIR, name);
  if (!filePath.startsWith(DATA_DIR + path.sep)) return null;
  return filePath;
}

function resolveMarkdownPath(name) {
  if (typeof name !== "string" || !MD_EXT.test(name.trim())) return null;
  return resolveName(name.trim());
}

async function exists(filePath) {
  try {
    await fsp.access(filePath);
    return true;
  } catch {
    return false;
  }
}

// "report.pdf" -> "report (1).pdf" -> "report (2).pdf" ...
async function uniqueName(name) {
  if (!(await exists(path.join(DATA_DIR, name)))) return name;
  const ext = path.extname(name);
  const base = name.slice(0, name.length - ext.length);
  for (let i = 1; i < 10000; i++) {
    const candidate = `${base} (${i})${ext}`;
    if (!(await exists(path.join(DATA_DIR, candidate)))) return candidate;
  }
  return `${base} (${crypto.randomUUID()})${ext}`;
}

async function statEntry(name) {
  try {
    const st = await fsp.stat(path.join(DATA_DIR, name));
    if (!st.isFile()) return null;
    return { name, size: st.size, mtime: st.mtimeMs };
  } catch {
    return null;
  }
}

async function listFiles() {
  const names = (await fsp.readdir(DATA_DIR)).filter((n) => !n.startsWith("."));
  const entries = (await Promise.all(names.map(statEntry))).filter(Boolean);
  entries.sort((a, b) =>
    a.name.localeCompare(b.name, undefined, { numeric: true, sensitivity: "base" })
  );
  return entries;
}

async function writeFileAtomic(filePath, content) {
  const tmp = path.join(DATA_DIR, TMP_PREFIX + crypto.randomUUID());
  try {
    await fsp.writeFile(tmp, content, "utf8");
    await fsp.rename(tmp, filePath);
  } catch (err) {
    await fsp.unlink(tmp).catch(() => {});
    throw err;
  }
}

// ---- Auth (only active when ADMIN_PASSWORD is set) ----
const SESSION_COOKIE = "ss_session";
const sessionToken = ADMIN_PASSWORD
  ? crypto.createHmac("sha256", ADMIN_PASSWORD).update("server-storage-session").digest("hex")
  : "";

function safeEqual(a, b) {
  const ha = crypto.createHash("sha256").update(String(a)).digest();
  const hb = crypto.createHash("sha256").update(String(b)).digest();
  return crypto.timingSafeEqual(ha, hb);
}

function readCookie(req, name) {
  const header = req.headers.cookie || "";
  for (const part of header.split(";")) {
    const idx = part.indexOf("=");
    if (idx > -1 && part.slice(0, idx).trim() === name) {
      return part.slice(idx + 1).trim();
    }
  }
  return "";
}

function isAuthed(req) {
  if (!ADMIN_PASSWORD) return true;
  const auth = req.headers.authorization || "";
  if (auth.startsWith("Bearer ") && safeEqual(auth.slice(7), ADMIN_PASSWORD)) return true;
  const cookie = readCookie(req, SESSION_COOKIE);
  return Boolean(cookie) && safeEqual(cookie, sessionToken);
}

function requireAuth(req, res, next) {
  if (isAuthed(req)) return next();
  res.status(401).json({ error: "Login required" });
}

function sessionCookie(req, value, maxAge) {
  const secure =
    req.secure || String(req.headers["x-forwarded-proto"] || "").includes("https");
  return (
    `${SESSION_COOKIE}=${value}; Path=/; HttpOnly; SameSite=Strict; Max-Age=${maxAge}` +
    (secure ? "; Secure" : "")
  );
}

const loginFailures = new Map(); // ip -> { count, resetAt }
const LOGIN_WINDOW_MS = 10 * 60 * 1000;
const LOGIN_MAX_FAILURES = 10;

app.get("/api/session", (req, res) => {
  res.set("Cache-Control", "no-store");
  res.json({ authRequired: Boolean(ADMIN_PASSWORD), authed: isAuthed(req) });
});

app.post("/api/login", (req, res) => {
  if (!ADMIN_PASSWORD) return res.json({ ok: true });
  const ip = req.headers["x-forwarded-for"] || req.socket.remoteAddress || "";
  const now = Date.now();
  let entry = loginFailures.get(ip);
  if (entry && entry.resetAt < now) {
    loginFailures.delete(ip);
    entry = null;
  }
  if (entry && entry.count >= LOGIN_MAX_FAILURES) {
    return res.status(429).json({ error: "Too many attempts. Try again later." });
  }
  const password = req.body && req.body.password;
  if (typeof password !== "string" || !safeEqual(password, ADMIN_PASSWORD)) {
    if (!entry) {
      entry = { count: 0, resetAt: now + LOGIN_WINDOW_MS };
      loginFailures.set(ip, entry);
    }
    entry.count++;
    return res.status(401).json({ error: "Wrong password" });
  }
  loginFailures.delete(ip);
  res.set("Set-Cookie", sessionCookie(req, sessionToken, 60 * 60 * 24 * 30));
  res.json({ ok: true });
});

app.post("/api/logout", (req, res) => {
  res.set("Set-Cookie", sessionCookie(req, "", 0));
  res.json({ ok: true });
});

app.get("/healthz", (req, res) => res.json({ ok: true }));

// ---- Static ----
// Uploaded files are untrusted: never let the browser sniff them, and run
// uploaded HTML/SVG in a sandbox (scripts work, but with an opaque origin so
// they cannot act as this site).
app.use(
  "/data",
  express.static(DATA_DIR, {
    index: false,
    dotfiles: "ignore",
    setHeaders(res, filePath) {
      res.setHeader("X-Content-Type-Options", "nosniff");
      if (ACTIVE_EXT.test(filePath)) {
        res.setHeader(
          "Content-Security-Policy",
          "sandbox allow-scripts allow-forms allow-popups allow-modals"
        );
      }
      if (res.req.query.download !== undefined) {
        const name = path.basename(filePath);
        res.setHeader(
          "Content-Disposition",
          `attachment; filename*=UTF-8''${encodeURIComponent(name)}`
        );
      }
    },
  }),
  (req, res) => res.status(404).json({ error: "File not found" })
);
app.use(express.static(path.join(__dirname, "public")));

// ---- File listing ----
// Legacy: plain array of names.
app.get("/files", async (req, res, next) => {
  try {
    res.json((await listFiles()).map((f) => f.name));
  } catch (err) {
    next(err);
  }
});

app.get("/api/files", async (req, res, next) => {
  try {
    const files = await listFiles();
    let disk = null;
    try {
      const st = await fsp.statfs(DATA_DIR);
      disk = { free: st.bavail * st.bsize, total: st.blocks * st.bsize };
    } catch {
      /* statfs unsupported */
    }
    res.set("Cache-Control", "no-store");
    res.json({
      files,
      count: files.length,
      totalSize: files.reduce((sum, f) => sum + f.size, 0),
      disk,
      maxUploadBytes: MAX_UPLOAD_MB ? MAX_UPLOAD_MB * 1024 * 1024 : null,
    });
  } catch (err) {
    next(err);
  }
});

app.get("/api/files/:name", async (req, res) => {
  const entry = isValidName(req.params.name) ? await statEntry(req.params.name) : null;
  if (!entry) return res.status(404).json({ error: "File not found" });
  res.set("Cache-Control", "no-store");
  res.json(entry);
});

// ---- Markdown API ----
app.get("/md/:name", async (req, res, next) => {
  const filePath = resolveMarkdownPath(req.params.name);
  if (!filePath) {
    return res.status(400).json({ error: "Invalid markdown file name" });
  }
  try {
    const [content, st] = await Promise.all([
      fsp.readFile(filePath, "utf8"),
      fsp.stat(filePath),
    ]);
    res.set("Cache-Control", "no-store");
    res.json({ name: path.basename(filePath), content, mtime: st.mtimeMs });
  } catch (err) {
    if (err.code === "ENOENT") return res.status(404).json({ error: "File not found" });
    next(err);
  }
});

// Body: { content, baseMtime?, force? }
// baseMtime is the mtime the editor loaded; if the file changed since then the
// save is rejected with 409 unless force is set.
app.put("/md/:name", requireAuth, async (req, res, next) => {
  const filePath = resolveMarkdownPath(req.params.name);
  if (!filePath) {
    return res.status(400).json({ error: "Invalid markdown file name" });
  }
  const { content, baseMtime, force } = req.body || {};
  if (typeof content !== "string") {
    return res.status(400).json({ error: "content must be a string" });
  }
  try {
    const current = await fsp.stat(filePath).catch(() => null);
    if (current && !force && baseMtime !== undefined && current.mtimeMs !== baseMtime) {
      return res.status(409).json({
        error: baseMtime === null
          ? "A file with this name already exists"
          : "File was changed by someone else",
        mtime: current.mtimeMs,
      });
    }
    await writeFileAtomic(filePath, content);
    const st = await fsp.stat(filePath);
    res.status(current ? 200 : 201).json({
      name: path.basename(filePath),
      size: st.size,
      mtime: st.mtimeMs,
      created: !current,
    });
  } catch (err) {
    next(err);
  }
});

// ---- Upload ----
// Files are streamed to a hidden temp name and moved into place when complete,
// so half-finished uploads are never listed or served.
const upload = multer({
  storage: multer.diskStorage({
    destination: (req, file, cb) => cb(null, DATA_DIR),
    filename: (req, file, cb) => cb(null, TMP_PREFIX + crypto.randomUUID()),
  }),
  limits: MAX_UPLOAD_MB ? { fileSize: MAX_UPLOAD_MB * 1024 * 1024 } : undefined,
});

// POST /upload?conflict=overwrite|rename|error   (default: overwrite)
// multipart field "file", one or more.
app.post("/upload", requireAuth, upload.array("file"), async (req, res, next) => {
  const incoming = req.files || [];
  const cleanup = () =>
    Promise.all(incoming.map((f) => fsp.unlink(f.path).catch(() => {})));
  try {
    if (!incoming.length) {
      return res.status(400).json({ error: "No file uploaded" });
    }
    const conflict = ["rename", "error"].includes(req.query.conflict)
      ? req.query.conflict
      : "overwrite";

    const saved = [];
    for (const file of incoming) {
      // multer hands us latin1; browsers send utf8. NFC keeps macOS names sane.
      let name = Buffer.from(file.originalname, "latin1").toString("utf8");
      name = path.basename(name.replace(/\\/g, "/")).normalize("NFC").trim();
      if (!isValidName(name)) {
        await cleanup();
        return res.status(400).json({ error: `Invalid file name: ${name}` });
      }
      if (conflict === "rename") {
        name = await uniqueName(name);
      } else if (conflict === "error" && (await exists(path.join(DATA_DIR, name)))) {
        await cleanup();
        return res.status(409).json({ error: `File already exists: ${name}` });
      }
      await fsp.rename(file.path, path.join(DATA_DIR, name));
      saved.push({ filename: name, originalname: name, size: file.size });
    }

    res.status(201).json({ ...saved[0], files: saved });
  } catch (err) {
    await cleanup();
    next(err);
  }
});

// ---- Delete / rename ----
app.delete("/file/:name", requireAuth, async (req, res, next) => {
  const filePath = resolveName(req.params.name);
  if (!filePath) {
    return res.status(400).json({ error: "Invalid file path" });
  }
  try {
    await fsp.unlink(filePath);
    res.status(204).send();
  } catch (err) {
    if (err.code === "ENOENT") return res.status(404).json({ error: "File not found" });
    next(err);
  }
});

// Body: { name: "new-name.ext" }
app.patch("/file/:name", requireAuth, async (req, res, next) => {
  const from = resolveName(req.params.name);
  const newName =
    req.body && typeof req.body.name === "string"
      ? req.body.name.normalize("NFC").trim()
      : "";
  const to = resolveName(newName);
  if (!from || !to) {
    return res.status(400).json({ error: "Invalid file name" });
  }
  try {
    if (!(await exists(from))) return res.status(404).json({ error: "File not found" });
    if (from !== to && (await exists(to))) {
      return res.status(409).json({ error: "A file with that name already exists" });
    }
    await fsp.rename(from, to);
    res.json(await statEntry(newName));
  } catch (err) {
    next(err);
  }
});

// ---- Errors ----
app.use((err, req, res, next) => {
  if (res.headersSent) return next(err);
  if (err instanceof multer.MulterError) {
    const tooLarge = err.code === "LIMIT_FILE_SIZE";
    return res.status(tooLarge ? 413 : 400).json({
      error: tooLarge ? `File too large (max ${MAX_UPLOAD_MB} MB)` : err.message,
    });
  }
  const status = err.status || err.statusCode || 500;
  if (status >= 500) console.error("Unhandled error:", err);
  res.status(status).json({
    error: status >= 500 ? "Internal server error" : err.message,
  });
});

// Remove temp files left behind by uploads that were cut off by a restart.
async function sweepTempFiles(maxAgeMs = 24 * 60 * 60 * 1000) {
  try {
    for (const name of await fsp.readdir(DATA_DIR)) {
      if (!name.startsWith(TMP_PREFIX)) continue;
      const p = path.join(DATA_DIR, name);
      const st = await fsp.stat(p).catch(() => null);
      if (st && Date.now() - st.mtimeMs > maxAgeMs) await fsp.unlink(p).catch(() => {});
    }
  } catch (err) {
    console.error("Temp sweep failed:", err.message);
  }
}

if (require.main === module) {
  sweepTempFiles();
  const server = app.listen(PORT, () => {
    console.log(`Server is running on port ${PORT}`);
    console.log(`Data dir: ${DATA_DIR}`);
    console.log(
      ADMIN_PASSWORD
        ? "Writes require login (ADMIN_PASSWORD is set)"
        : "Writes are open to everyone (set ADMIN_PASSWORD to protect them)"
    );
  });
  for (const sig of ["SIGTERM", "SIGINT"]) {
    process.on(sig, () => {
      server.close(() => process.exit(0));
      setTimeout(() => process.exit(0), 5000).unref();
    });
  }
}

module.exports = { app, isValidName };
