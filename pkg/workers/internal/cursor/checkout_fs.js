"use strict";

const fs = require("node:fs");
const path = require("node:path");

// Planning and merge checks use this tree instead of the host filesystem.
function checkoutFS(root, { FileNotFoundError, WriteFailedError, InvalidGrepPatternError }) {
  root = fs.realpathSync(root);
  const privateNames = new Set([".git", ".superplane"]);
  const normalize = (name) => path.posix.resolve("/", name || "/");
  const evidence = new Map([
    ["/superplane-input/pr.diff", "cursor-pr.diff"],
    ["/superplane-input/merge-confidence.snapshot", "cursor-merge-confidence.snapshot"],
  ]);

  function locate(name) {
    const evidenceFile = evidence.get(normalize(name));
    if (evidenceFile) {
      const destination = path.join(__dirname, evidenceFile);
      const stat = fs.lstatSync(destination, { throwIfNoEntry: false });
      if (stat && (!stat.isFile() || stat.nlink !== 1)) throw new FileNotFoundError(name);
      return { destination, stat };
    }
    let destination = root;
    let stat;
    for (const segment of normalize(name).split("/").filter(Boolean)) {
      if (privateNames.has(segment)) throw new FileNotFoundError(name);
      destination = path.join(destination, segment);
      stat = fs.lstatSync(destination, { throwIfNoEntry: false });
      if (stat && !stat.isDirectory() && !(stat.isFile() && stat.nlink === 1)) throw new FileNotFoundError(name);
    }
    return { destination, stat: destination === root ? fs.statSync(root) : stat };
  }

  function inspect(name) {
    try { return locate(name); } catch (error) {
      if (error instanceof FileNotFoundError || ["ENOENT", "ENOTDIR"].includes(error.code)) return {};
      throw error;
    }
  }

  async function* list(prefix, { excludes = [], maxDepth = Infinity, limit = Infinity } = {}) {
    const start = normalize(prefix);
    let remaining = limit;
    function* walk(name, depth) {
      const { destination, stat } = inspect(name);
      if (!stat?.isDirectory() || depth > maxDepth || remaining <= 0) return;
      const entries = fs.readdirSync(destination, { withFileTypes: true })
        .filter((item) => !privateNames.has(item.name))
        .map((item) => [item.name, item.isDirectory() && depth < maxDepth ? item.name + "/" : item.name])
        .sort(([, left], [, right]) => left < right ? -1 : left > right ? 1 : 0);
      for (const [item] of entries) {
        if (remaining <= 0) return;
        const child = path.posix.join(name, item);
        const relative = path.posix.relative(start, child);
        if (excludes.some((pattern) => path.matchesGlob(pattern.includes("/") ? relative : item, pattern))) continue;
        const checked = inspect(child).stat;
        if (!checked) continue;
        if (checked.isDirectory() && depth < maxDepth) {
          yield* walk(child, depth + 1);
        } else {
          remaining--;
          yield checked.isDirectory() ? { path: child, kind: "directory" } : { path: child, size: checked.size };
        }
      }
    }
    yield* walk(start, 1);
  }

  async function read(name) {
    const { destination, stat } = inspect(name);
    if (!stat?.isFile()) throw new FileNotFoundError(name);
    // O_NOFOLLOW also protects the final path if it changed after inspection.
    return fs.readFileSync(destination, { flag: fs.constants.O_RDONLY | fs.constants.O_NOFOLLOW });
  }

  return {
    list, read,
    async stat(name) {
      const { stat } = inspect(name);
      return { kind: !stat ? "missing" : stat.isDirectory() ? "directory" : "file" };
    },
    async *glob(pattern, dir, { limit = Infinity } = {}) {
      let found = 0;
      for await (const entry of list(dir)) {
        if (found >= limit) return;
        if (path.matchesGlob(path.posix.relative(normalize(dir), entry.path), pattern)) {
          found++;
          yield entry;
        }
      }
    },
    async *grep({ pattern, path: start, glob, excludes, caseInsensitive, maxResults = Infinity }) {
      let expression;
      try { expression = new RegExp(pattern, caseInsensitive ? "i" : ""); } catch { throw new InvalidGrepPatternError(pattern); }
      const name = normalize(start);
      const entries = inspect(name).stat?.isFile() ? [{ path: name }] : list(name, { excludes });
      let found = 0;
      for await (const entry of entries) {
        if (glob && !path.matchesGlob(glob.includes("/") ? entry.path.slice(1) : path.basename(entry.path), glob)) continue;
        const content = (await read(entry.path)).toString("utf8");
        if (content.includes("\0")) continue;
        for (const [index, line] of content.split(/\r?\n/).entries()) {
          if (found >= maxResults) return;
          if (expression.test(line)) {
            found++;
            yield { path: entry.path, lineNumber: index + 1, line };
          }
        }
      }
    },
    async write(name, contents) {
    if (evidence.has(normalize(name))) throw new WriteFailedError(name);
      try {
        const { destination } = locate(name);
        fs.mkdirSync(path.dirname(destination), { recursive: true });
        fs.writeFileSync(destination, contents, { flag: fs.constants.O_NOFOLLOW | fs.constants.O_WRONLY | fs.constants.O_CREAT | fs.constants.O_TRUNC });
      } catch { throw new WriteFailedError(name); }
    },
    async delete(name) {
    if (evidence.has(normalize(name))) throw new WriteFailedError(name);
      const { destination, stat } = inspect(name);
      if (!stat?.isFile()) throw new FileNotFoundError(name);
      fs.unlinkSync(destination);
    },
  };
}

module.exports = { checkoutFS };
