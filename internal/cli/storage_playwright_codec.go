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
  const encode = (root) => {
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
      for (const [kind, constructor] of Object.entries(typedArrays)) {
        if (!(value instanceof constructor)) continue;
        if (value.byteOffset !== 0 || value.byteLength !== value.buffer.byteLength || specialObjects.has(value.buffer)) break;
        specialObjects.add(value);
        specialObjects.add(value.buffer);
        const bytes = new Uint8Array(value.buffer);
        let binary = "";
        for (let i = 0; i < bytes.length; i += 8192) binary += String.fromCharCode(...bytes.subarray(i, i + 8192));
        return {ta: {k: kind, b: btoa(binary)}};
      }
      const id = refs.size + 1;
      refs.set(value, id);
      if (Array.isArray(value)) {
        const keys = Object.keys(value);
        if (keys.length === value.length && keys.every((key, i) => key === String(i))) {
          return {a: value.map(visit), id};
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
  const decodePlaywrightValue = (root) => {
    const refs = new Map();
    const visit = (item) => {
      if (typeof item === "string" || typeof item === "number" || typeof item === "boolean") return item;
      if (!item || typeof item !== "object" || Array.isArray(item)) throw new Error("invalid encoded value");
      const tags = Object.keys(item);
      const tag = tags.find(key => key !== "id");
      const data = item[tag];
      if ((tag === "a" || tag === "o") && tags.length === 2 && Array.isArray(data)
          && Number.isSafeInteger(item.id) && !refs.has(item.id)) {
        const result = tag === "a" ? [] : {};
        refs.set(item.id, result);
        if (tag === "a") {
          for (const value of data) result.push(visit(value));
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
      if (tag === "ta" && typeof data?.b === "string" && Object.hasOwn(typedArrays, data.k)) {
        const bytes = Uint8Array.from(atob(data.b), c => c.charCodeAt(0));
        return new typedArrays[data.k](bytes.buffer);
      }
      throw new Error("unsupported or invalid Playwright record encoding");
    };
    return visit(root);
  };
`
