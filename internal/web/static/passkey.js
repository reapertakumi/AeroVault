// Passkeys (WebAuthn): turns the server's options into what the browser
// wants and the browser's answer back into JSON.
window.avPasskey = (() => {
  const b64u = (buf) => btoa(String.fromCharCode(...new Uint8Array(buf))).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
  const unb64u = (s) => Uint8Array.from(atob(s.replace(/-/g, '+').replace(/_/g, '/') + '==='.slice((s.length + 3) % 4)), (c) => c.charCodeAt(0));
  const supported = () => !!(window.PublicKeyCredential && window.isSecureContext && navigator.credentials);
  const cred = (c) => (c && { ...c, id: unb64u(c.id) });

  async function create(options) {
    const o = options.publicKey;
    const pk = { ...o, challenge: unb64u(o.challenge), user: { ...o.user, id: unb64u(o.user.id) },
      excludeCredentials: (o.excludeCredentials || []).map(cred) };
    const c = await navigator.credentials.create({ publicKey: pk });
    return {
      id: c.id, rawId: b64u(c.rawId), type: c.type,
      response: {
        clientDataJSON: b64u(c.response.clientDataJSON),
        attestationObject: b64u(c.response.attestationObject),
        transports: c.response.getTransports ? c.response.getTransports() : [],
      },
      clientExtensionResults: c.getClientExtensionResults ? c.getClientExtensionResults() : {},
    };
  }

  async function get(options) {
    const o = options.publicKey;
    const pk = { ...o, challenge: unb64u(o.challenge), allowCredentials: (o.allowCredentials || []).map(cred) };
    const c = await navigator.credentials.get({ publicKey: pk });
    return {
      id: c.id, rawId: b64u(c.rawId), type: c.type,
      response: {
        clientDataJSON: b64u(c.response.clientDataJSON),
        authenticatorData: b64u(c.response.authenticatorData),
        signature: b64u(c.response.signature),
        userHandle: c.response.userHandle ? b64u(c.response.userHandle) : null,
      },
      clientExtensionResults: c.getClientExtensionResults ? c.getClientExtensionResults() : {},
    };
  }
  return { supported, create, get };
})();
