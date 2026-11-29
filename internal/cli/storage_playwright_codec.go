package cli

// These are Playwright's storage-state tags, shared by export and restore.
// Check unsupported types explicitly instead of converting them to plain JSON.
const playwrightIndexedDBTypes = `
  const typedArrays = {
    i8: Int8Array, ui8: Uint8Array, ui8c: Uint8ClampedArray,
    i16: Int16Array, ui16: Uint16Array, i32: Int32Array, ui32: Uint32Array,
    f32: Float32Array, f64: Float64Array, bi64: BigInt64Array, bui64: BigUint64Array
  };
  const specialNumbers = {NaN, Infinity, "-Infinity": -Infinity, "-0": -0};
`

const playwrightIndexedDBEncode = `
  const base64 = (buffer) => {
    const bytes = new Uint8Array(buffer);
    let binary = "";
    for (let i = 0; i < bytes.length; i += 8192) binary += String.fromCharCode(...bytes.subarray(i, i + 8192));
    return btoa(binary);
  };
  const encode = (root, captureBlob) => {
    const refs = new Map();
    const specialObjects = new Set();
    const visit = (value) => {
      if (value === null) return {v: "null"};
      if (value === undefined) return {v: "undefined"};
      switch (typeof value) {
        case "number":
          return Number.isFinite(value) && !Object.is(value, -0) ? value : {v: Object.is(value, -0) ? "-0" : String(value)};
        case "boolean":
        case "string":
          return value;
        case "bigint":
          return {bi: String(value)};
      }
      if (specialObjects.has(value)) throw new Error("Playwright storage state cannot preserve shared special objects");
      if (refs.has(value)) return {ref: refs.get(value)};
      if (value instanceof Date && Number.isFinite(value.getTime())) {
        specialObjects.add(value);
        return {d: value.toISOString()};
      }
      if (value instanceof RegExp) {
        specialObjects.add(value);
        return {r: {p: value.source, f: value.flags}};
      }
      if (value instanceof ArrayBuffer && !value.resizable) {
        specialObjects.add(value);
        return {ab: {b: base64(value)}};
      }
      for (const [kind, constructor] of Object.entries(typedArrays)) {
        if (!(value instanceof constructor)) continue;
        if (value.byteOffset !== 0 || value.byteLength !== value.buffer.byteLength
            || value.buffer.resizable || specialObjects.has(value.buffer)) break;
        specialObjects.add(value);
        specialObjects.add(value.buffer);
        return {ta: {k: kind, b: base64(value.buffer)}};
      }
      const id = refs.size + 1;
      refs.set(value, id);
      if (captureBlob && value instanceof Blob) return {blob: captureBlob(value), id};
      if (value instanceof Map) return {m: Array.from(value, ([k, v]) => ({k: visit(k), v: visit(v)})), id};
      if (value instanceof Set) return {s: Array.from(value, visit), id};
      if (Array.isArray(value)) {
        const keys = Object.keys(value);
        if (keys.length === value.length && keys.every((key, i) => key === String(i))) {
          return {a: value.map(visit), id};
        }
        if (captureBlob && !Object.hasOwn(value, "__proto__")) {
          return {sparse: {length: value.length, entries: Object.entries(value).map(([k, v]) => ({k, v: visit(v)}))}, id};
        }
      } else if (Object.getPrototypeOf(value) === Object.prototype && !Object.hasOwn(value, "__proto__")) {
        return {o: Object.entries(value).map(([k, item]) => ({k, v: visit(item)})), id};
      }
      throw new Error("IndexedDB contains a value Playwright storage state cannot represent losslessly");
    };
    return visit(root);
  };
`

const playwrightIndexedDBDecode = `
  const fromBase64 = b => Uint8Array.from(atob(b), c => c.charCodeAt(0)).buffer;
  const decodePlaywrightValue = (root, native = false) => {
    const refs = new Map();
    const visit = (item) => {
      if (typeof item === "string" || typeof item === "number" || typeof item === "boolean") return item;
      if (!item || typeof item !== "object" || Array.isArray(item)) throw new Error("invalid encoded value");
      const tags = Object.keys(item);
      const tag = tags.find(key => key !== "id");
      const data = item[tag];
      if (native && tag === "blob" && tags.length === 2 && Number.isSafeInteger(item.id) && !refs.has(item.id)) {
        if (typeof data?.type !== "string" || typeof data.b !== "string") throw new Error("invalid encoded Blob");
        const bytes = fromBase64(data.b);
        let result;
        if (Object.hasOwn(data, "name")) {
          if (typeof data.name !== "string" || !Number.isInteger(data.lastModified)) throw new Error("invalid encoded File");
          result = new File([bytes], data.name, data);
        } else {
          result = new Blob([bytes], data);
        }
        refs.set(item.id, result);
        return result;
      }
      if (native && tag === "sparse" && tags.length === 2 && Number.isSafeInteger(item.id) && !refs.has(item.id)) {
        if (!Number.isInteger(data?.length) || data.length < 0 || data.length > 0xffffffff || !Array.isArray(data.entries)) {
          throw new Error("invalid encoded array");
        }
        const result = new Array(data.length);
        refs.set(item.id, result);
        for (const {k, v} of data.entries) {
          if (typeof k !== "string" || k === "__proto__" || Object.hasOwn(result, k)) throw new Error("invalid encoded array property");
          Object.defineProperty(result, k, {value: visit(v), enumerable: true, writable: true, configurable: true});
        }
        if (result.length !== data.length) throw new Error("encoded array index exceeds length");
        return result;
      }
      if (["a", "o", "m", "s"].includes(tag) && tags.length === 2 && Array.isArray(data)
          && Number.isSafeInteger(item.id) && !refs.has(item.id)) {
        const result = {a: () => [], o: () => ({}), m: () => new Map(), s: () => new Set()}[tag]();
        refs.set(item.id, result);
        if (tag === "a") {
          for (const value of data) result.push(visit(value));
        } else if (tag === "m") {
          for (const {k, v} of data) result.set(visit(k), visit(v));
        } else if (tag === "s") {
          for (const value of data) result.add(visit(value));
        } else {
          for (const {k, v} of data) {
            if (typeof k !== "string" || k === "__proto__" || Object.hasOwn(result, k)) throw new Error("invalid encoded property");
            result[k] = visit(v);
          }
        }
        return result;
      }
      if (tags.length !== 1) throw new Error("invalid encoded tags");
      if (tag === "ref" && refs.has(data)) return refs.get(data);
      if (tag === "v") {
        if (data === "null") return null;
        if (data === "undefined") return undefined;
        if (Object.hasOwn(specialNumbers, data)) return specialNumbers[data];
      }
      if (tag === "b" && typeof data === "boolean") return data;
      if (tag === "n" && typeof data === "number") return data;
      if (tag === "s" && typeof data === "string") return data;
      if (tag === "bi" && typeof data === "string" && /^-?\d+$/.test(data)) return BigInt(data);
      if (tag === "d" && typeof data === "string" && Number.isFinite(Date.parse(data))) return new Date(data);
      if (tag === "r" && typeof data?.p === "string" && typeof data.f === "string") return new RegExp(data.p, data.f);
      if (tag === "ab" && typeof data?.b === "string") return fromBase64(data.b);
      if (tag === "ta" && typeof data?.b === "string" && Object.hasOwn(typedArrays, data.k)) {
        return new typedArrays[data.k](fromBase64(data.b));
      }
      throw new Error("unsupported or invalid Playwright record encoding");
    };
    return visit(root);
  };
`
