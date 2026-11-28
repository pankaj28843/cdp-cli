(() => {
  const container = navigator.credentials;
  const binding = globalThis.__cdpVirtualWebAuthn;
  if (!container || typeof binding !== "function" || globalThis.__cdpVirtualWebAuthnResolve) return;

  const nativeGet = container.get.bind(container);
  const pending = new Map();
  let nextID = 0;
  const encode = (buffer) => {
    const bytes = ArrayBuffer.isView(buffer)
      ? new Uint8Array(buffer.buffer, buffer.byteOffset, buffer.byteLength)
      : new Uint8Array(buffer);
    return btoa(Array.from(bytes, (byte) => String.fromCharCode(byte)).join(""))
      .replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
  };
  const decode = (value) =>
    Uint8Array.from(atob(value.replace(/-/g, "+").replace(/_/g, "/")), (byte) => byte.charCodeAt(0)).buffer;

  const withProperties = (prototype, properties) => Object.create(prototype,
    Object.fromEntries(Object.entries(properties).map(([name, value]) =>
      [name, { value, enumerable: true }])));

  const credentialFrom = (assertion) => {
    const { id, clientDataJSON, authenticatorData, signature, userHandle } = assertion;
    const response = withProperties(AuthenticatorAssertionResponse.prototype, {
      clientDataJSON: decode(clientDataJSON),
      authenticatorData: decode(authenticatorData),
      signature: decode(signature),
      userHandle: userHandle ? decode(userHandle) : null,
    });
    return withProperties(PublicKeyCredential.prototype, {
      id,
      type: "public-key",
      rawId: decode(id),
      authenticatorAttachment: "platform",
      response,
      getClientExtensionResults: () => ({}),
      toJSON: () => ({
        id, rawId: id, type: "public-key", authenticatorAttachment: "platform",
        response: { clientDataJSON, authenticatorData, signature, userHandle },
        clientExtensionResults: {},
      }),
    });
  };

  Object.defineProperty(globalThis, "__cdpVirtualWebAuthnResolve", {
    value: ({ id, assertion }) => pending.get(id)?.(assertion),
  });

  Object.defineProperty(container, "get", {
    configurable: true,
    async value(options) {
      const request = options?.publicKey;
      if (!request) return nativeGet(options);
      const signal = options.signal;
      if (signal?.aborted) throw signal.reason;

      const id = ++nextID;
      const payload = JSON.stringify({
        id,
        rpId: request.rpId,
        challenge: encode(request.challenge),
        allowedIDs: request.allowCredentials?.map(({ id }) => encode(id)),
      });
      return new Promise((resolve, reject) => {
        const cleanup = () => {
          pending.delete(id);
          clearTimeout(timer);
          signal?.removeEventListener("abort", abort);
        };
        const abort = () => {
          cleanup();
          reject(signal.reason);
        };
        const denied = () => new DOMException("No usable virtual WebAuthn credential", "NotAllowedError");
        const timer = setTimeout(() => {
          cleanup();
          reject(denied());
        }, Math.min(request.timeout ?? 60000, 120000));
        pending.set(id, (assertion) => {
          cleanup();
          try {
            if (!assertion) throw denied();
            resolve(credentialFrom(assertion));
          } catch (error) {
            reject(error);
          }
        });
        signal?.addEventListener("abort", abort, { once: true });
        try {
          binding(payload);
        } catch (error) {
          cleanup();
          reject(error);
        }
      });
    },
  });
})();
