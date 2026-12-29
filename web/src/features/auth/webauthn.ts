// SPDX-License-Identifier: AGPL-3.0-only

// The JSON forms of WebAuthn options and credentials (WebAuthn Level 3), which
// not every TypeScript DOM library declares yet.
type JSONCredentials = {
  parseCreationOptionsFromJSON(o: unknown): PublicKeyCredentialCreationOptions;
  parseRequestOptionsFromJSON(o: unknown): PublicKeyCredentialRequestOptions;
};

/** Whether this browser can use passkeys through their JSON forms. */
export const passkeysSupported = () =>
  typeof PublicKeyCredential !== 'undefined' &&
  'parseRequestOptionsFromJSON' in PublicKeyCredential;

const toJSON = (c: Credential | null) =>
  (c as { toJSON(): Record<string, unknown> } | null)?.toJSON();

/** Creates a passkey with the server's creation options, as JSON for the server. */
export async function createPasskey(options: unknown) {
  const publicKey = (
    PublicKeyCredential as unknown as JSONCredentials
  ).parseCreationOptionsFromJSON(options);
  return toJSON(await navigator.credentials.create({ publicKey }));
}

/** Gets a passkey's assertion for the server's request options, as JSON for the server. */
export async function getPasskey(options: unknown) {
  const publicKey = (PublicKeyCredential as unknown as JSONCredentials).parseRequestOptionsFromJSON(
    options,
  );
  return toJSON(await navigator.credentials.get({ publicKey }));
}
