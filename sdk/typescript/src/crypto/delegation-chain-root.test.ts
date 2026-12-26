/**
 * A delegation chain is held to a trusted root and to the delegate the verifier
 * expects. Every chain here is consistent: each delegation is signed by its
 * delegator and follows from the one before. That alone gives no authority, as
 * anyone can sign such a chain from a key of their own.
 */
import { describe, it, expect } from 'vitest';
import { generateKeyPair } from './ed25519';
import { createDelegation, publicKeyToDidKey, verifyDelegationChain } from './delegation';

async function chainFromFreshRoot() {
  const [root, agent, leaf] = await Promise.all([generateKeyPair(), generateKeyPair(), generateKeyPair()]);
  const first = await createDelegation({
    delegatorKeyPair: root,
    delegatePublicKey: agent.publicKey,
    scopes: ['search', 'memory.read'],
  });
  const second = await createDelegation({
    delegatorKeyPair: agent,
    delegatePublicKey: leaf.publicKey,
    scopes: ['search'],
    parentExpiresAt: first.expiresAt,
  });
  return {
    chain: [first, second],
    rootDid: publicKeyToDidKey(root.publicKey),
    agentDid: publicKeyToDidKey(agent.publicKey),
    leafDid: publicKeyToDidKey(leaf.publicKey),
  };
}

describe('verifyDelegationChain trustedRoots', () => {
  it('refuses a consistent chain whose root delegator is not trusted', async () => {
    const trusted = await chainFromFreshRoot();
    const stranger = await chainFromFreshRoot();
    const options = { trustedRoots: [trusted.rootDid] };

    const refused = await verifyDelegationChain(stranger.chain, options);
    expect(refused.valid).toBe(false);
    expect(refused.rootChecked).toBe(true);
    expect(refused.results[0].error).toBe(`Untrusted root: delegator ${stranger.rootDid} is not in trustedRoots`);

    const accepted = await verifyDelegationChain(trusted.chain, options);
    expect(accepted.valid).toBe(true);
    expect(accepted.rootChecked).toBe(true);
  });

  it('does not take trust in a later delegator for trust in the root', async () => {
    const { chain, agentDid } = await chainFromFreshRoot();
    expect((await verifyDelegationChain(chain, { trustedRoots: [agentDid] })).valid).toBe(false);
  });

  it('trusts no root when the list is empty', async () => {
    const { chain } = await chainFromFreshRoot();
    expect((await verifyDelegationChain(chain, { trustedRoots: [] })).valid).toBe(false);
  });

  it('refuses the chain when trustedRoots is set to something other than an array', async () => {
    const { chain, rootDid } = await chainFromFreshRoot();
    for (const trustedRoots of [`${rootDid} and more`, null] as unknown as string[][]) {
      const result = await verifyDelegationChain(chain, { trustedRoots });
      expect(result.valid).toBe(false);
      expect(result.results[0].error).toBe('trustedRoots must be an array of delegator DIDs');
    }
  });

  it('says the root was not checked when trustedRoots is not set, and leaves the verdict as it was', async () => {
    const { chain } = await chainFromFreshRoot();
    const result = await verifyDelegationChain(chain);
    expect(result.rootChecked).toBe(false);
    expect(result.valid).toBe(true);
    expect((await verifyDelegationChain([])).rootChecked).toBe(false);
  });
});

describe('verifyDelegationChain expectedDelegate', () => {
  it('refuses a chain that ends in another delegate', async () => {
    const { chain, agentDid, leafDid } = await chainFromFreshRoot();

    // The delegate of an earlier delegation is not the one the chain ends in.
    const refused = await verifyDelegationChain(chain, { expectedDelegate: agentDid });
    expect(refused.valid).toBe(false);
    expect(refused.results[0].error).toBeUndefined();
    expect(refused.results[1].error).toBe(`Unexpected delegate: the chain ends in ${leafDid}, not in ${agentDid}`);

    expect((await verifyDelegationChain(chain, { expectedDelegate: leafDid })).valid).toBe(true);
  });

  it('checks the root and the delegate of a chain of one delegation', async () => {
    const { chain, rootDid, agentDid, leafDid } = await chainFromFreshRoot();
    const one = chain.slice(0, 1);
    const verdict = async (root: string, delegate: string) =>
      (await verifyDelegationChain(one, { trustedRoots: [root], expectedDelegate: delegate })).valid;
    expect(await verdict(rootDid, agentDid)).toBe(true);
    expect(await verdict(leafDid, agentDid)).toBe(false);
    expect(await verdict(rootDid, leafDid)).toBe(false);
  });
});
