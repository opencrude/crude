// The private files of a Crude shell that runs in this browser: its drafts
// and view state. Go reads and writes them through the Node-shaped fs that
// wasm_exec.js expects, so SQLite works on them as on a computer. They live
// in memory, and every change goes to IndexedDB as one image: a page that the
// phone kills comes back with files that match each other, and SQLite rolls
// back a write that was not complete.
'use strict';

(() => {
  const S_IFDIR = 0o040000;
  const S_IFREG = 0o100000;
  const O_WRONLY = 1, O_RDWR = 2, O_CREAT = 64, O_EXCL = 128, O_TRUNC = 512, O_APPEND = 1024, O_DIRECTORY = 65536;

  const problem = (code) => Object.assign(new Error(code), { code });

  class DeviceFiles {
    // save(changes) keeps a map of path to bytes, or null for a removed file.
    // It returns a promise, and one save runs at a time.
    constructor(save, log) {
      this.save = save;
      this.log = log;
      this.nodes = new Map([['/', this.directory()]]);
      this.open = new Map();
      this.nextFD = 100;
      this.nextInode = 1;
      this.dirty = new Set();
      this.saving = null;
      this.partial = '';
      this.decoder = new TextDecoder();
      this.fs = this.build();
    }

    directory() {
      return { mode: S_IFDIR | 0o700, time: Date.now(), ino: ++this.nextInode || 1 };
    }

    file(data = new Uint8Array(0)) {
      return { mode: S_IFREG | 0o600, time: Date.now(), ino: ++this.nextInode || 1, data, size: data.length };
    }

    // load restores the files that an earlier page kept.
    load(files) {
      for (const [path, data] of files) {
        this.makeParents(path);
        this.nodes.set(path, this.file(data));
      }
    }

    makeParents(path) {
      const parts = path.split('/').slice(1, -1);
      let at = '';
      for (const part of parts) {
        at += '/' + part;
        if (!this.nodes.has(at)) this.nodes.set(at, this.directory());
      }
    }

    resolve(path) {
      const out = [];
      for (const part of String(path).split('/')) {
        if (part === '..') out.pop();
        else if (part && part !== '.') out.push(part);
      }
      return '/' + out.join('/');
    }

    find(path) {
      const node = this.nodes.get(path);
      if (!node) throw problem('ENOENT');
      return node;
    }

    parentOf(path) {
      const parent = this.nodes.get(path.slice(0, path.lastIndexOf('/')) || '/');
      if (!parent) throw problem('ENOENT');
      if (!(parent.mode & S_IFDIR)) throw problem('ENOTDIR');
      return parent;
    }

    handle(fd) {
      const entry = this.open.get(fd);
      if (!entry) throw problem('EBADF');
      return entry;
    }

    changed(path) {
      this.dirty.add(path);
      this.saving ??= Promise.resolve().then(() => this.flush());
    }

    // flush keeps every change since the last image. The image is taken
    // before the first wait, so no later write can mix into it.
    async flush() {
      try {
        while (this.dirty.size) {
          const changes = new Map();
          for (const path of this.dirty) {
            const node = this.nodes.get(path);
            changes.set(path, node?.data ? node.data.slice(0, node.size) : null);
          }
          this.dirty.clear();
          await this.save(changes);
        }
      } catch (error) {
        this.log(`Crude could not save on this device: ${error}`);
      } finally {
        this.saving = null;
      }
    }

    // settled resolves when every change is kept.
    async settled() {
      while (this.saving) await this.saving;
    }

    resize(node, size) {
      if (size > node.data.length) {
        const grown = new Uint8Array(Math.max(size, node.data.length * 2, 4096));
        grown.set(node.data.subarray(0, node.size));
        node.data = grown;
      } else if (size < node.size) node.data.fill(0, size, node.size);
      node.size = size;
      node.time = Date.now();
    }

    stats(node) {
      const directory = !!(node.mode & S_IFDIR);
      const size = directory ? 0 : node.size;
      return {
        dev: 1, ino: node.ino, mode: node.mode, nlink: 1, uid: 0, gid: 0, rdev: 0, size,
        blksize: 4096, blocks: Math.ceil(size / 512), atimeMs: node.time, mtimeMs: node.time, ctimeMs: node.time,
        isDirectory: () => directory,
      };
    }

    console(bytes) {
      this.partial += this.decoder.decode(bytes, { stream: true });
      const end = this.partial.lastIndexOf('\n');
      if (end < 0) return;
      this.log(this.partial.slice(0, end));
      this.partial = this.partial.slice(end + 1);
    }

    build() {
      const files = this;
      // Go calls every function with a callback(error, result) at the end.
      const call = (fn) => (...args) => {
        const done = args.pop();
        let result;
        try {
          result = fn(...args);
        } catch (error) {
          done(error.code ? error : problem('EIO'));
          return;
        }
        done(null, result);
      };
      const at = (fn) => call((path, ...rest) => fn(files.resolve(path), ...rest));
      const refuse = call(() => { throw problem('ENOSYS'); });
      const nothing = call(() => undefined);
      return {
        constants: { O_WRONLY, O_RDWR, O_CREAT, O_EXCL, O_TRUNC, O_APPEND, O_DIRECTORY },
        writeSync(fd, bytes) {
          files.console(bytes);
          return bytes.length;
        },
        open: at((path, flags, mode) => {
          let node = files.nodes.get(path);
          if (node && flags & O_CREAT && flags & O_EXCL) throw problem('EEXIST');
          if (!node) {
            if (!(flags & O_CREAT)) throw problem('ENOENT');
            files.parentOf(path);
            node = files.file();
            node.mode = S_IFREG | mode & 0o777;
            files.nodes.set(path, node);
            files.changed(path);
          }
          const directory = !!(node.mode & S_IFDIR);
          if (directory && flags & (O_WRONLY | O_RDWR)) throw problem('EISDIR');
          if (!directory && flags & O_DIRECTORY) throw problem('ENOTDIR');
          if (flags & O_TRUNC && !directory && node.size) {
            files.resize(node, 0);
            files.changed(path);
          }
          const fd = files.nextFD++;
          files.open.set(fd, { path, node, at: 0, append: !!(flags & O_APPEND) });
          return fd;
        }),
        close: call((fd) => {
          files.handle(fd);
          files.open.delete(fd);
        }),
        read: call((fd, buffer, offset, length, position) => {
          const entry = files.handle(fd);
          if (!entry.node.data) throw problem('EISDIR');
          const from = position ?? entry.at;
          const n = Math.max(0, Math.min(length, entry.node.size - from));
          buffer.set(entry.node.data.subarray(from, from + n), offset);
          if (position === null || position === undefined) entry.at += n;
          return n;
        }),
        write: call((fd, buffer, offset, length, position) => {
          const bytes = buffer.subarray(offset, offset + length);
          if (fd === 1 || fd === 2) {
            files.console(bytes);
            return length;
          }
          const entry = files.handle(fd);
          const streamed = position === null || position === undefined;
          const to = entry.append ? entry.node.size : streamed ? entry.at : position;
          if (to + length > entry.node.size) files.resize(entry.node, to + length);
          entry.node.data.set(bytes, to);
          entry.node.time = Date.now();
          if (streamed) entry.at = to + length;
          // A file that was removed or replaced keeps only its open handles.
          if (files.nodes.get(entry.path) === entry.node) files.changed(entry.path);
          return length;
        }),
        ftruncate: call((fd, length) => {
          const entry = files.handle(fd);
          files.resize(entry.node, length);
          if (files.nodes.get(entry.path) === entry.node) files.changed(entry.path);
        }),
        truncate: at((path, length) => {
          files.resize(files.find(path), length);
          files.changed(path);
        }),
        stat: at((path) => files.stats(files.find(path))),
        lstat: at((path) => files.stats(files.find(path))),
        fstat: call((fd) => files.stats(files.handle(fd).node)),
        mkdir: at((path, mode) => {
          if (files.nodes.has(path)) throw problem('EEXIST');
          files.parentOf(path);
          const node = files.directory();
          node.mode = S_IFDIR | mode & 0o777;
          files.nodes.set(path, node);
        }),
        readdir: at((path) => {
          if (!(files.find(path).mode & S_IFDIR)) throw problem('ENOTDIR');
          const prefix = path === '/' ? '/' : path + '/';
          return [...files.nodes.keys()].filter((name) => name.length > prefix.length && name.startsWith(prefix) && !name.includes('/', prefix.length))
            .map((name) => name.slice(prefix.length));
        }),
        unlink: at((path) => {
          if (files.find(path).mode & S_IFDIR) throw problem('EISDIR');
          files.nodes.delete(path);
          files.changed(path);
        }),
        rmdir: at((path) => {
          if (!(files.find(path).mode & S_IFDIR)) throw problem('ENOTDIR');
          if ([...files.nodes.keys()].some((name) => name.startsWith(path + '/'))) throw problem('ENOTEMPTY');
          files.nodes.delete(path);
        }),
        rename: call((from, to) => {
          from = files.resolve(from);
          to = files.resolve(to);
          const node = files.find(from);
          files.parentOf(to);
          if (node.mode & S_IFDIR) {
            for (const [name, child] of [...files.nodes]) {
              if (!name.startsWith(from + '/')) continue;
              files.nodes.delete(name);
              files.nodes.set(to + name.slice(from.length), child);
              if (child.data) {
                files.changed(name);
                files.changed(to + name.slice(from.length));
              }
            }
          }
          files.nodes.delete(from);
          files.nodes.set(to, node);
          for (const entry of files.open.values()) if (entry.node === node) entry.path = to;
          if (node.data) {
            files.changed(from);
            files.changed(to);
          }
        }),
        chmod: at((path, mode) => {
          const node = files.find(path);
          node.mode = node.mode & ~0o777 | mode & 0o777;
        }),
        fchmod: call((fd, mode) => {
          const { node } = files.handle(fd);
          node.mode = node.mode & ~0o777 | mode & 0o777;
        }),
        utimes: at((path, atime, mtime) => { files.find(path).time = mtime * 1000; }),
        fsync: nothing, chown: nothing, fchown: nothing, lchown: nothing,
        readlink: at((path) => { files.find(path); throw problem('EINVAL'); }),
        link: refuse, symlink: refuse,
      };
    }
  }

  // The images of one device's files in IndexedDB.
  const images = {
    db: null,
    async openDB() {
      this.db ??= await new Promise((resolve, reject) => {
        const request = indexedDB.open('crude-files', 1);
        request.onupgradeneeded = () => request.result.createObjectStore('files');
        request.onsuccess = () => resolve(request.result);
        request.onerror = () => reject(request.error);
      });
      return this.db;
    },
    async load() {
      const db = await this.openDB();
      return new Promise((resolve, reject) => {
        const files = new Map();
        const tx = db.transaction('files', 'readonly');
        tx.objectStore('files').openCursor().onsuccess = (event) => {
          const cursor = event.target.result;
          if (!cursor) return;
          files.set(cursor.key, cursor.value);
          cursor.continue();
        };
        tx.oncomplete = () => resolve(files);
        tx.onerror = () => reject(tx.error);
      });
    },
    async save(changes) {
      const db = await this.openDB();
      return new Promise((resolve, reject) => {
        const tx = db.transaction('files', 'readwrite');
        const store = tx.objectStore('files');
        for (const [path, data] of changes) {
          if (data) store.put(data, path);
          else store.delete(path);
        }
        tx.oncomplete = () => resolve();
        tx.onerror = () => reject(tx.error);
        tx.onabort = () => reject(tx.error);
      });
    },
  };

  globalThis.crudeDeviceFiles = { DeviceFiles, images };
})();
