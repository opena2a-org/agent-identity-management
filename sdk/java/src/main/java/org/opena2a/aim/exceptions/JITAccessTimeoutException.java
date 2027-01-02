package org.opena2a.aim.exceptions;

/**
 * Thrown when the wait for a just-in-time (JIT) approval ends at its timeout
 * with the request still undecided: no administrator approved or denied it in
 * that time, or no answer about it could be read.
 *
 * <p>The action was not approved and must not run. The request itself is not
 * withdrawn: an administrator can still decide it afterwards, and a later
 * {@link org.opena2a.aim.client.AIMClient#waitForApproval(String, int)} with
 * {@link #getVerificationId()} reads that decision.</p>
 *
 * <p>It is a {@link VerificationException}, so code that catches that class
 * also catches this one.</p>
 */
public class JITAccessTimeoutException extends VerificationException {

    private final String verificationId;
    private final int timeoutSeconds;

    /**
     * Creates a new JITAccessTimeoutException.
     *
     * @param verificationId the ID of the verification that was still undecided
     * @param timeoutSeconds the time the wait was given, in seconds
     */
    public JITAccessTimeoutException(String verificationId, int timeoutSeconds) {
        super("Timeout waiting for JIT approval after " + timeoutSeconds + " seconds");
        this.verificationId = verificationId;
        this.timeoutSeconds = timeoutSeconds;
    }

    /**
     * Gets the ID of the verification that was still undecided.
     *
     * @return the verification ID
     */
    public String getVerificationId() {
        return verificationId;
    }

    /**
     * Gets the time the wait was given.
     *
     * @return the timeout in seconds
     */
    public int getTimeoutSeconds() {
        return timeoutSeconds;
    }
}
