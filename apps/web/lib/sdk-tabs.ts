/**
 * The SDK quickstart content shared by the dashboard (zero state and side panel)
 * and cloud's get-started page, and the Java steps of the agent first-run panel. The
 * SDK page, the register-agent modal, the first-run panel's Python steps and
 * sdk-setup-guide still carry their own install copy; new
 * install-teaching surfaces should read this table instead of adding a fifth.
 *
 * `origin` is this deployment's own web origin, which proxies /api/* to the
 * backend; pass "" for the hosted default (the SDK's built-in URL) or during
 * prerender, and each command falls back accordingly.
 */

export type SdkLang = "python" | "typescript" | "java";

export interface SdkTab {
  key: SdkLang;
  label: string;
  /** Terminal line that installs the SDK and, where the SDK has one, signs in. */
  install: (origin: string) => string;
  /** Minimal working example against the shipped SDK. */
  code: (origin: string) => string;
  docsHref: string;
  docsLabel: string;
  /** Shown under the example when the flow needs explaining. */
  note?: string;
}

export const SDK_TABS: readonly SdkTab[] = [
  {
    key: "python",
    label: "Python",
    install: (origin) => (origin ? `pip install aim-sdk && aim-sdk login --url ${origin}` : "pip install aim-sdk && aim-sdk login"),
    docsHref: "https://opena2a.org/docs/aim/quick-start",
    docsLabel: "Quick start",
    note:
      "The SDK creates an Ed25519 keypair on your machine, registers the agent under your account and stores the credentials in ~/.aim/. The private key never leaves your machine.",
    code: () => `from aim_sdk import secure

agent = secure("my-first-agent", capabilities=["db:read"])

@agent.perform_action(capability="db:read")
def get_customer(customer_id):
    return db.query(
        "SELECT * FROM customers WHERE id = ?",
        customer_id,
    )`,
  },
  {
    // TypeScript shows the AIMClient API: @opena2a/aim-sdk 1.3.0 exports no
    // secure() and its only bin is aim-arp, not a login command, so a pip-style
    // command quickstart would not run there.
    key: "typescript",
    label: "TypeScript",
    install: () => "npm install @opena2a/aim-sdk",
    docsHref: "https://github.com/opena2a-org/agent-identity-management/tree/main/sdk/typescript",
    docsLabel: "TypeScript SDK reference",
    // registerAgent() sends the key; an api_keys row always references an agent, and an
    // API-key registration lands in the key's organization (middleware/api_key.go).
    note:
      "The client authenticates with an API key, read from AIM_API_KEY and sent in the X-API-Key header. Create the key under Developers, then Credentials (/dashboard/credentials), for an agent that already exists: every API key belongs to one agent, and registerAgent() registers the new agent in the key's organization. An API key alone does not give the client an agent identity: registerAgent() generates the new agent's own Ed25519 key pair in your process and sends AIM only its public key.",
    code: (origin) => `import { AIMClient, AgentType } from "@opena2a/aim-sdk";

const client = new AIMClient({
  baseUrl: "${origin || "https://api.aim.opena2a.org"}",
  apiKey: process.env.AIM_API_KEY,
});

const agent = await client.registerAgent({
  name: "my-first-agent",
  agentType: AgentType.LANGCHAIN,
  capabilities: ["db:read"],
});

const result = await client.verifyAction({
  action: "db:read",
  resource: "users_table",
});`,
  },
  {
    key: "java",
    label: "Java",
    install: () =>
      "git clone https://github.com/opena2a-org/agent-identity-management.git && mvn -f agent-identity-management/sdk/java -DskipTests install",
    docsHref: "https://github.com/opena2a-org/agent-identity-management/tree/main/sdk/java",
    docsLabel: "Java SDK reference",
    // AIMClient.secure() throws "No SDK credentials found" without one of these, and a clone carries neither.
    note:
      "The commands above build the Java SDK from source and install org.opena2a:aim-sdk:2.0.0 in your local Maven repository, where your pom.xml can depend on it. The sdk-java-v2.0.0 release tag publishes that version to Maven Central; from then on a pom.xml can name it without this build. AIMClient.secure() reads its credentials from the AIM_REFRESH_TOKEN environment variable or ~/.aim/sdk_credentials.json, and a clone of the repository carries neither. Download an SDK archive from Developers, then SDK & docs (/dashboard/sdk): the archive includes .aim/sdk_credentials.json, and the SDK copies it to ~/.aim/ the first time it runs from the unzipped folder.",
    code: () => `import org.opena2a.aim.client.AIMClient;

AIMClient agent = AIMClient.secure("my-first-agent");

User user = agent.performAction("db:read", "users_table", () ->
    userRepository.findById(userId)
);`,
  },
];
