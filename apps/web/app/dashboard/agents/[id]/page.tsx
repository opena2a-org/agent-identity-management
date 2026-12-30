"use client";

import { useState, useEffect, useMemo, useRef } from "react";
import { decodeJwtPayload } from "@/lib/jwt-payload";
import { useRouter, useSearchParams } from "next/navigation";
import {
  ArrowLeft,
  Bot,
  Shield,
  AlertTriangle,
  ExternalLink,
  Edit,
  Trash2,
  CheckCircle,
  Loader2,
  KeyRound,
  Tag,
  Ban,
  Play,
  TrendingDown,
  TrendingUp,
  Bell,
  Activity,
  MoreHorizontal,
} from "lucide-react";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import {
  AGENT_DETAIL_TAB_GROUPS,
  agentDetailSectionId,
  resolveAgentDetailTab,
  type AgentDetailTabGroup,
} from "@/lib/agent-detail-tabs";
import { Badge } from "@/components/ui/badge";
import { Separator } from "@/components/ui/separator";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { DetectMCPServersDialog } from "@/components/agents/detect-mcp-servers-dialog";
import { MCPServerSelector } from "@/components/agents/mcp-server-selector";
import { MCPServerList } from "@/components/agents/mcp-server-list";
import { AgentCapabilities } from "@/components/agents/agent-capabilities";
import { api, Agent } from "@/lib/api";
import { agentLifecycleActs } from "@/lib/agent-lifecycle-acts";
import { RegisterAgentModal } from "@/components/modals/register-agent-modal";
import { ViolationsTab } from "@/components/agent/violations-tab";
import { KeyVaultTab } from "@/components/agent/key-vault-tab";
import { APIKeysTab } from "@/components/agent/api-keys-tab";
import { TrustScoreBreakdown } from "@/components/agent/trust-score-breakdown";
import { DriftScoreCard } from "@/components/agent/drift-score-card";
import { AgentTagsTab } from "@/components/agent/tags-tab";
import { FirstRunPanel } from "@/components/agent/first-run-panel";
import { RefusedCallFinding } from "@/components/agent/refused-call-finding";
import { refusedCallFinding, type RefusedCallFinding as RefusedCall } from "@/lib/refused-call";
import { DeleteAgentDialog } from "@/components/agents/delete-agent-dialog";
import { rememberAgentDeleted } from "@/lib/agent-delete";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Skeleton } from "@/components/ui/skeleton";
import { ActionOutcome } from "@/components/ui/action-outcome";
import { RecordPathRefusalAlert } from "@/components/ui/record-path-refusal-alert";
import {
  actionSuccess,
  describeActionFailure,
  type ActionFailureContext,
  type ActionOutcome as ActionOutcomeState,
} from "@/lib/action-outcome";
import { recordPathRefusal, type RecordPathRefusal } from "@/lib/record-path-refusal";
import { AuthGuard } from "@/components/auth-guard";

interface MCPServer {
  id: string;
  name: string;
  url?: string;
  description?: string;
  command?: string;
  args?: string[];
  status?: string;
  verificationStatus?: string;
  isActive?: boolean;
  trustScore?: number;
  lastVerifiedAt?: string;
  createdAt: string;
  capabilities?: string[];
}

// A lifecycle failure is described from its status. The one stated `code` the page reads,
// the record path's refusal, is shown in an alert of its own (reportLifecycleFailure).
function lifecycleFailure(action: string): ActionFailureContext {
  return {
    action,
    missing: {
      reason: "This agent no longer exists in your organization.",
      link: { label: "Back to agents", href: "/dashboard/agents" },
    },
  };
}

export default function AgentDetailsPage({
  params,
}: {
  params: Promise<{ id: string }>;
}) {
  const router = useRouter();
  const searchParams = useSearchParams();
  const [agentId, setAgentId] = useState<string | null>(null);

  // URL-based tab persistence
  const [activeTab, setActiveTab] = useState<AgentDetailTabGroup>(() => resolveAgentDetailTab(searchParams.get("tab")).group);
  // A pre-grouping ?tab= value names a section inside its group; land on it once the agent has rendered.
  const initialSection = useRef(resolveAgentDetailTab(searchParams.get("tab")).section);
  const [agent, setAgent] = useState<Agent | null>(null);
  const [allAgents, setAllAgents] = useState<Agent[]>([]);
  const [allMCPServers, setAllMCPServers] = useState<MCPServer[]>([]);
  const [isLoading, setIsLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [refreshKey, setRefreshKey] = useState(0);
  const [userRole, setUserRole] = useState<
    "admin" | "manager" | "member" | "viewer"
  >("viewer");
  const [verifying, setVerifying] = useState(false);
  const [suspending, setSuspending] = useState(false);
  const [reactivating, setReactivating] = useState(false);
  const [showEditModal, setShowEditModal] = useState(false);
  const [showDeleteConfirm, setShowDeleteConfirm] = useState(false);
  const [showSuspendConfirm, setShowSuspendConfirm] = useState(false);
  const [showDetectDialog, setShowDetectDialog] = useState(false);
  const [lifecycleOutcome, setLifecycleOutcome] = useState<ActionOutcomeState | null>(null);
  const [lifecycleRefusal, setLifecycleRefusal] = useState<RecordPathRefusal | null>(null);
  const [events, setEvents] = useState<any[]>([]);
  const [agentActivity, setAgentActivity] = useState<any[]>([]);
  const [detectedMCPs, setDetectedMCPs] = useState<any[]>([]);
  const [agentAlerts, setAgentAlerts] = useState<any[]>([]);
  const [trustScoreHistory, setTrustScoreHistory] = useState<any[]>([]);
  const [activityPage, setActivityPage] = useState(1);
  const ACTIVITY_PAGE_SIZE = 20;

  // Extract agent ID from params Promise
  useEffect(() => {
    params.then(({ id }) => setAgentId(id));
  }, [params]);

  // Fetch agent data - parallelized for performance
  useEffect(() => {
    if (!agentId) return;

    async function fetchData() {
      setIsLoading(true);
      setError(null);

      try {
        // First, fetch the main agent data (required for page to render)
        const agentData = await api.getAgent(agentId!);

        // Run all secondary API calls in parallel for faster loading
        const [
          trustBreakdownResult,
          agentsResult,
          mcpServersResult,
          eventsResult,
          activityResult,
          detectionResult,
          alertsResult,
          historyResult,
          agentMCPsResult,
        ] = await Promise.allSettled([
          api.getTrustScoreBreakdown(agentId!),
          api.listAgents(),
          api.listMCPServers(100, 0),
          api.getRecentVerificationEvents(60),
          api.getSingleAgentActivity(agentId!),
          api.getDetectionStatus(agentId!),
          api.getAgentAlerts(agentId!, 50, 0),
          api.getAgentTrustScoreHistory(agentId!),
          api.getAgentMCPServers(agentId!),
        ]);

        // Process trust score breakdown
        if (trustBreakdownResult.status === "fulfilled" && typeof trustBreakdownResult.value?.overall === "number") {
          agentData.trustScore = trustBreakdownResult.value.overall;
        }

        setAgent(agentData);

        // Process agents list
        if (agentsResult.status === "fulfilled") {
          setAllAgents(agentsResult.value.agents || []);
        }

        // Process MCP servers
        let mcpServers: MCPServer[] = [];
        if (mcpServersResult.status === "fulfilled") {
          mcpServers = mcpServersResult.value.mcpServers || [];
          setAllMCPServers(mcpServers);
        }

        // Process verification events
        if (eventsResult.status === "fulfilled") {
          setEvents(eventsResult.value.events?.filter((e: any) => e.agentId === agentId) || []);
        }

        // Process agent activity
        if (activityResult.status === "fulfilled") {
          setAgentActivity(activityResult.value.activities || []);
        }

        // Process detection status
        if (detectionResult.status === "fulfilled") {
          setDetectedMCPs(detectionResult.value.detectedMCPs || []);
        }

        // Process agent alerts
        if (alertsResult.status === "fulfilled") {
          setAgentAlerts(alertsResult.value.alerts || []);
        }

        // Process trust score history
        if (historyResult.status === "fulfilled") {
          setTrustScoreHistory(historyResult.value.history || []);
        }

        // Process agent's connected MCP servers
        if (agentMCPsResult.status === "fulfilled") {
          const agentMCPsResponse = agentMCPsResult.value;
          if (agentMCPsResponse.mcpServers && agentMCPsResponse.mcpServers.length > 0) {
            const mcpServerIds = agentMCPsResponse.mcpServers.map((s: any) => s.id);

            // Merge new servers into allMCPServers
            const existingIds = new Set(mcpServers.map(s => s.id));
            const newServers = agentMCPsResponse.mcpServers
              .filter((s: any) => !existingIds.has(s.id))
              .map((s: any) => ({
                ...s,
                created_at: s.createdAt || new Date().toISOString(),
              } as MCPServer));

            if (newServers.length > 0) {
              setAllMCPServers(prev => [...prev, ...newServers]);
            }

            // Update agent's talks_to for consistency
            agentData.talksTo = mcpServerIds;
            setAgent({ ...agentData });
          }
        }
      } catch (err: any) {
        console.error("Failed to fetch agent data:", err);
        setError(err.message || "Failed to load agent details");
      } finally {
        setIsLoading(false);
      }
    }

    fetchData();
  }, [agentId, refreshKey]);

  // Extract user role from token for permissions
  useEffect(() => {
    const token = api.getToken?.();
    if (!token) return;
    try {
      const payload = decodeJwtPayload(token);
      if (!payload) throw new Error("token payload is not decodable");
      const role = (payload.role as any) || "viewer";
      setUserRole(role);
    } catch {}
  }, []);

  const handleRefresh = () => {
    setRefreshKey((prev) => prev + 1);
  };

  // Scroll a deep-linked section into view once the agent (and so the section) has rendered.
  useEffect(() => {
    const section = initialSection.current;
    if (isLoading || !agent || !section) return;
    // The section can enter the DOM a beat after the agent state settles, so retry briefly.
    let attempts = 0;
    let timer: number | undefined;
    const tryScroll = () => {
      const el = document.getElementById(agentDetailSectionId(section));
      if (el) {
        initialSection.current = null;
        el.scrollIntoView({ block: "start" });
        return;
      }
      if (attempts++ < 30) timer = window.setTimeout(tryScroll, 100);
    };
    tryScroll();
    return () => {
      if (timer !== undefined) window.clearTimeout(timer);
    };
  }, [agent, isLoading]);

  // Handle tab change with URL update
  const handleTabChange = (tab: string) => {
    setActiveTab(resolveAgentDetailTab(tab).group);
    const params = new URLSearchParams(searchParams.toString());
    params.set('tab', tab);
    router.push(`?${params.toString()}`, { scroll: false });
  };

  const canEdit = ["admin", "manager", "member"].includes(userRole);
  const canManage = ["admin", "manager"].includes(userRole);

  // Each lifecycle act starts with nothing stated beside the actions.
  const clearLifecycleOutcome = () => {
    setLifecycleOutcome(null);
    setLifecycleRefusal(null);
  };

  // A reactivation or a verification the server refused because its audit record could not
  // be written changed nothing, and the person did nothing wrong: it is stated in a neutral
  // alert with when to try again. Any other failure is a reason and a next step.
  const reportLifecycleFailure = (e: unknown, action: string) => {
    const refusal = recordPathRefusal(e, action);
    if (refusal) {
      setLifecycleRefusal(refusal);
    } else {
      setLifecycleOutcome(describeActionFailure(e, lifecycleFailure(action)));
    }
  };

  const handleVerify = async () => {
    if (!agentId) return;
    setVerifying(true);
    clearLifecycleOutcome();
    try {
      await api.verifyAgent(agentId);
      setLifecycleOutcome(actionSuccess("Agent verified."));
      handleRefresh();
    } catch (e) {
      reportLifecycleFailure(e, "verify this agent");
    } finally {
      setVerifying(false);
    }
  };

  const handleSuspend = async () => {
    if (!agentId) return;
    setSuspending(true);
    clearLifecycleOutcome();
    try {
      await api.suspendAgent(agentId);
      setLifecycleOutcome(
        actionSuccess("Agent suspended. It cannot authenticate or act until you reactivate it.")
      );
      handleRefresh();
    } catch (e) {
      reportLifecycleFailure(e, "suspend this agent");
    } finally {
      setSuspending(false);
      setShowSuspendConfirm(false);
    }
  };

  const handleReactivate = async () => {
    if (!agentId) return;
    setReactivating(true);
    clearLifecycleOutcome();
    try {
      await api.reactivateAgent(agentId);
      setLifecycleOutcome(actionSuccess("Agent reactivated. It can authenticate and act again."));
      handleRefresh();
    } catch (e) {
      reportLifecycleFailure(e, "reactivate this agent");
    } finally {
      setReactivating(false);
    }
  };

  // Get trust score color
  const getTrustColor = (score: number): string => {
    if (score >= 80) return "text-success-text bg-success-fill";
    if (score >= 60) return "text-warning-text bg-warning-fill";
    return "text-danger-text bg-danger-fill";
  };

  // Check if agent is verified
  const isVerified = agent?.status === "verified";
  // Verify, Suspend and Reactivate render only where the server's transition table allows
  // the act; no act is offered on a revoked agent.
  const lifecycleActs = agentLifecycleActs(agent?.status);

  // Status-badge color mapping (mirrors the agents list page so the detail
  // header and the list page describe the same agent the same way — fixes
  // issue 165, where the detail page rendered a generic "Active/Inactive" pill
  // derived from status that read as a second, contradicting status next to
  // the "Verified" badge).
  const getStatusBadgeClass = (status: string): string => {
    switch (status) {
      case "verified":
        return "bg-success-fill text-success-text";
      case "pending":
        return "bg-warning-fill text-warning-text";
      case "suspended":
      case "revoked":
        return "bg-danger-fill text-danger-text";
      default:
        return "bg-glass-inset-gray text-ink-secondary";
    }
  };

  // Create mapping from MCP server name to ID for clickable navigation
  const serverNameToId = new Map<string, string>();
  allMCPServers.forEach((server) => {
    serverNameToId.set(server.name, server.id);
  });

  // Get connected MCP server names and details
  const connectedMCPServers = useMemo(() => {
    if (!agent?.talksTo || allMCPServers.length === 0) return [];

    // Filter MCP servers that this agent talks to
    return allMCPServers
      .filter((server) => agent.talksTo?.includes(server.id))
      .map((server) => server.name);
  }, [agent?.talksTo, allMCPServers]);

  // Get connected MCP server details with capabilities
  const connectedMCPServerDetails = useMemo(() => {
    if (!agent?.talksTo || allMCPServers.length === 0) return [];

    return allMCPServers.filter((server) => agent.talksTo?.includes(server.id));
  }, [agent?.talksTo, allMCPServers]);

  // Loading state
  if (isLoading) {
    return (
      <div className="space-y-6">
        {/* Header skeleton */}
        <div>
          <Skeleton className="h-8 w-40 mb-4" />
          <div className="flex items-start justify-between gap-4">
            <div className="flex items-start gap-4">
              <Skeleton className="h-16 w-16 rounded-xl" />
              <div>
                <div className="flex items-center gap-2 mb-2">
                  <Skeleton className="h-8 w-64" />
                  <Skeleton className="h-6 w-6 rounded-full" />
                </div>
                <Skeleton className="h-4 w-80 mb-2" />
                <div className="flex items-center gap-2 flex-wrap">
                  <Skeleton className="h-6 w-20 rounded-full" />
                  <Skeleton className="h-6 w-16 rounded-full" />
                  <Skeleton className="h-6 w-28 rounded-full" />
                </div>
              </div>
            </div>
            <div className="flex items-center gap-2">
              <Skeleton className="h-9 w-24" />
              <Skeleton className="h-9 w-24" />
              <Skeleton className="h-9 w-24" />
            </div>
          </div>
        </div>

        <Separator />

        {/* Info cards skeleton */}
        <div className="grid gap-4 md:grid-cols-3">
          {[...Array(3)].map((_, i) => (
            <div key={i} className="p-4 border rounded-lg">
              <Skeleton className="h-4 w-32 mb-3" />
              <Skeleton className="h-7 w-16" />
            </div>
          ))}
        </div>

        {/* Tabs skeleton */}
        <div className="space-y-4">
          <div className="flex gap-2">
            <Skeleton className="h-9 w-32" />
            <Skeleton className="h-9 w-40" />
            <Skeleton className="h-9 w-28" />
          </div>
          <div className="p-4 border rounded-lg space-y-3">
            {[...Array(4)].map((_, i) => (
              <Skeleton key={i} className="h-14 w-full" />
            ))}
          </div>
        </div>
      </div>
    );
  }

  // Error state
  if (error || !agent) {
    return (
      <div className="flex items-center justify-center min-h-[400px]">
        <Card className="max-w-md">
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-destructive">
              <AlertTriangle className="h-5 w-5" />
              Error Loading Agent
            </CardTitle>
          </CardHeader>
          <CardContent>
            <p className="text-muted-foreground mb-4">
              {error ||
                "Agent not found or you do not have permission to view it."}
            </p>
            <Button
              variant="outline"
              onClick={() => router.push("/dashboard/agents")}
            >
              <ArrowLeft className="mr-2 h-4 w-4" />
              Back to Agents
            </Button>
          </CardContent>
        </Card>
      </div>
    );
  }

  return (
    <AuthGuard>
      <div className="space-y-6">
      {/* Header */}
      <div>
        <Button
          variant="ghost"
          size="sm"
          onClick={() => router.push("/dashboard/agents")}
          className="mb-4"
        >
          <ArrowLeft className="mr-2 h-4 w-4" />
          Back to Agents
        </Button>

        <div className="flex flex-col gap-4 lg:flex-row lg:items-start lg:justify-between">
          <div className="flex min-w-0 items-start gap-4">
            <div className="flex h-16 w-16 flex-shrink-0 items-center justify-center rounded-xl bg-primary/10">
              <Bot className="h-8 w-8 text-primary" />
            </div>
            <div className="min-w-0">
              <div className="flex items-center gap-2 mb-1">
                <h1 className="min-w-0 break-words text-3xl font-bold">{agent.name}</h1>
                {isVerified && (
                  <span title="Verified">
                    <Shield className="h-6 w-6 text-success-text" />
                  </span>
                )}
              </div>
              <p className="text-muted-foreground mb-2">{agent.description}</p>
              <div className="flex items-center gap-2 flex-wrap">
                <Badge variant="outline">{agent.agentType}</Badge>
                <Badge className={`capitalize ${getStatusBadgeClass(agent.status)}`}>
                  {agent.status}
                </Badge>
                <Badge
                  className={getTrustColor((agent.trustScore ?? 0) * 100)}
                >
                  Trust: {Math.round((agent.trustScore ?? 0) * 100)}%
                </Badge>
              </div>
            </div>
          </div>

          {/* Action Buttons */}
          <div className="flex gap-2 flex-wrap">
            <MCPServerSelector
              agentId={agent.id}
              currentMCPServers={agent.talksTo ?? []}
              onSelectionComplete={handleRefresh}
              variant="outline"
            />
            {canEdit && (
              <Button variant="outline" onClick={() => setShowEditModal(true)}>
                <Edit className="h-4 w-4 mr-1" /> Edit
              </Button>
            )}
            {/* Non-modal, so the menu releases the page before the dialog it opens takes focus. */}
            <DropdownMenu modal={false}>
              <DropdownMenuTrigger asChild>
                <Button variant="outline">
                  <MoreHorizontal className="h-4 w-4 mr-1" aria-hidden="true" /> More
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuItem onSelect={() => setShowDetectDialog(true)}>
                  Detect MCP servers
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
            {/* A verified agent has nothing left to verify: show the state as a
                status badge, not as a disabled action. */}
            {canManage && isVerified && (
              <Badge variant="success" className="self-center">
                <CheckCircle className="h-3.5 w-3.5" aria-hidden="true" />
                Verified
              </Badge>
            )}
            {canManage && lifecycleActs.verify === "offered" && (
              <Button
                onClick={handleVerify}
                disabled={verifying}
                className="rounded-pill"
              >
                {verifying ? (
                  <>
                    <Loader2 className="h-4 w-4 mr-1 animate-spin" />{" "}
                    Verifying...
                  </>
                ) : (
                  <>
                    <CheckCircle className="h-4 w-4 mr-1" /> Verify agent
                  </>
                )}
              </Button>
            )}
            {canManage && lifecycleActs.suspend && (
              <Button
                variant="outline"
                onClick={() => setShowSuspendConfirm(true)}
                disabled={suspending}
                className="rounded-pill border-warning-border text-warning-text hover:bg-warning-fill"
              >
                {suspending ? (
                  <>
                    <Loader2 className="h-4 w-4 mr-1 animate-spin" />{" "}
                    Suspending...
                  </>
                ) : (
                  <>
                    <Ban className="h-4 w-4 mr-1" /> Suspend
                  </>
                )}
              </Button>
            )}
            {canManage && lifecycleActs.reactivate && (
              <Button
                variant="outline"
                onClick={handleReactivate}
                disabled={reactivating}
                className="rounded-pill border-success-border text-success-text hover:bg-success-fill"
              >
                {reactivating ? (
                  <>
                    <Loader2 className="h-4 w-4 mr-1 animate-spin" />{" "}
                    Reactivating...
                  </>
                ) : (
                  <>
                    <Play className="h-4 w-4 mr-1" /> Reactivate
                  </>
                )}
              </Button>
            )}
            {canManage && (
              <Button
                variant="destructive"
                onClick={() => setShowDeleteConfirm(true)}
              >
                <Trash2 className="h-4 w-4 mr-1" /> Delete
              </Button>
            )}
          </div>
        </div>

        <ActionOutcome
          outcome={lifecycleOutcome}
          onDismiss={() => setLifecycleOutcome(null)}
          className="mt-4"
        />
        <RecordPathRefusalAlert refusal={lifecycleRefusal} className="mt-4" />
      </div>

      <Separator />

      {/* Next steps for an agent that has not connected yet; renders nothing afterwards */}
      <FirstRunPanel agent={agent} />

      {/* Agent Info Cards */}
      <div className="grid gap-4 md:grid-cols-3">
        <Card>
          <CardHeader className="pb-3">
            <CardTitle className="text-sm font-medium text-muted-foreground">
              MCP Connections
            </CardTitle>
          </CardHeader>
          <CardContent>
            <div className="text-2xl font-bold">
              {connectedMCPServers.length + detectedMCPs.length}
            </div>
            <p className="text-xs text-muted-foreground mt-1">
              {connectedMCPServers.length > 0 && detectedMCPs.length > 0
                ? `${connectedMCPServers.length} connected, ${detectedMCPs.length} detected`
                : connectedMCPServers.length > 0
                ? `Connected MCP server${connectedMCPServers.length !== 1 ? "s" : ""}`
                : detectedMCPs.length > 0
                ? `Auto-detected server${detectedMCPs.length !== 1 ? "s" : ""}`
                : "No MCP servers"}
            </p>
          </CardContent>
        </Card>

        <Card>
          <CardHeader className="pb-3">
            <CardTitle className="text-sm font-medium text-muted-foreground">
              Trust Score
            </CardTitle>
          </CardHeader>
          <CardContent>
            <div
              className={`text-2xl font-bold ${getTrustColor((agent.trustScore ?? 0) * 100).split(" ")[0]}`}
            >
              {Math.round((agent.trustScore ?? 0) * 100)}%
            </div>
            <p className="text-xs text-muted-foreground mt-1">
              {(agent.trustScore ?? 0) * 100 >= 80
                ? "High trust"
                : (agent.trustScore ?? 0) * 100 >= 60
                  ? "Medium trust"
                  : "Low trust"}
            </p>
          </CardContent>
        </Card>

        <Card>
          <CardHeader className="pb-3">
            <CardTitle className="text-sm font-medium text-muted-foreground">
              Verification Status
            </CardTitle>
          </CardHeader>
          <CardContent>
            <div className="text-2xl font-bold">
              {isVerified ? (
                <Shield className="h-8 w-8 text-success-text" />
              ) : (
                <AlertTriangle className="h-8 w-8 text-warning-text" />
              )}
            </div>
            <p className="text-xs text-muted-foreground mt-1">
              {isVerified ? "Verified agent" : "Pending verification"}
            </p>
          </CardContent>
        </Card>
      </div>

      {/* Tabs: four groups; the nine pre-grouping tab names still deep-link (lib/agent-detail-tabs.ts) */}
      <Tabs value={activeTab} onValueChange={handleTabChange} className="space-y-4">
        <TabsList aria-label="Agent sections" className="flex w-full sm:w-auto sm:inline-flex">
          {AGENT_DETAIL_TAB_GROUPS.map((group) => (
            <TabsTrigger key={group.value} value={group.value} className="flex-1 px-2 text-xs sm:flex-none sm:px-3.5 sm:text-sm">
              {group.label}
            </TabsTrigger>
          ))}
        </TabsList>

        <TabsContent value="overview" className="space-y-4">
          <section id={agentDetailSectionId("details")} aria-label="Details" className="scroll-mt-4 space-y-4">
            <Card>
              <CardHeader>
                <CardTitle>Agent details</CardTitle>
                <CardDescription>
                  Detailed information about this agent
                </CardDescription>
              </CardHeader>
              <CardContent>
                <div className="grid gap-4">
                  <div className="grid grid-cols-3 items-center gap-4">
                    <span className="text-sm font-medium text-muted-foreground">
                      Agent ID:
                    </span>
                    <span className="col-span-2 text-sm font-mono">
                      {agent.id}
                    </span>
                  </div>
                  <Separator />
                  <div className="grid grid-cols-3 items-center gap-4">
                    <span className="text-sm font-medium text-muted-foreground">
                      Name:
                    </span>
                    <span className="col-span-2 text-sm">{agent.name}</span>
                  </div>
                  <Separator />
                  <div className="grid grid-cols-3 items-center gap-4">
                    <span className="text-sm font-medium text-muted-foreground">
                      Type:
                    </span>
                    <span className="col-span-2 text-sm">{agent.agentType}</span>
                  </div>
                  <Separator />
                  <div className="grid grid-cols-3 items-center gap-4">
                    <span className="text-sm font-medium text-muted-foreground">
                      Description:
                    </span>
                    <span className="col-span-2 text-sm">
                      {agent.description}
                    </span>
                  </div>
                  <Separator />
                  <div className="grid grid-cols-3 items-center gap-4">
                    <span className="text-sm font-medium text-muted-foreground">
                      Status:
                    </span>
                    <span className="col-span-2 text-sm">
                      <Badge className={`capitalize ${getStatusBadgeClass(agent.status)}`}>
                        {agent.status}
                      </Badge>
                    </span>
                  </div>
                  <Separator />
                  <div className="grid grid-cols-3 items-center gap-4">
                    <span className="text-sm font-medium text-muted-foreground">
                      Verified:
                    </span>
                    <span className="col-span-2 text-sm">
                      {isVerified ? (
                        <Badge className="bg-success-fill text-success-text">
                          Verified
                        </Badge>
                      ) : (
                        <Badge variant="secondary">Unverified</Badge>
                      )}
                    </span>
                  </div>
                  <Separator />
                  <div className="grid grid-cols-3 items-center gap-4">
                    <span className="text-sm font-medium text-muted-foreground">
                      Protocols Agent Uses:
                    </span>
                    <span className="col-span-2 text-sm">
                      <Badge variant="secondary">MCP</Badge>
                    </span>
                  </div>
                  <Separator />
                  <div className="grid grid-cols-3 items-center gap-4">
                    <span className="text-sm font-medium text-muted-foreground">
                      Trust Score:
                    </span>
                    <span className="col-span-2 text-sm">
                      <Badge
                        className={getTrustColor((agent.trustScore ?? 0) * 100)}
                      >
                        {Math.round((agent.trustScore ?? 0) * 100)}%
                      </Badge>
                    </span>
                  </div>
                  <Separator />
                  <div className="grid grid-cols-3 items-center gap-4">
                    <span className="text-sm font-medium text-muted-foreground">
                      Created:
                    </span>
                    <span className="col-span-2 text-sm">
                      {new Date(agent.createdAt).toLocaleString()}
                    </span>
                  </div>
                  <Separator />
                  <div className="grid grid-cols-3 items-center gap-4">
                    <span className="text-sm font-medium text-muted-foreground">
                      Created By:
                    </span>
                    <span className="col-span-2 text-sm">
                      {agent.createdByName || agent.createdByEmail ? (
                        <div className="flex flex-col gap-1">
                          {agent.createdByName && (
                            <span className="font-medium">{agent.createdByName}</span>
                          )}
                          {agent.createdByEmail && (
                            <span className="text-muted-foreground">{agent.createdByEmail}</span>
                          )}
                          {agent.createdBySdkTokenId && (
                            <Button
                              variant="link"
                              size="sm"
                              className="p-0 h-auto text-xs text-primary justify-start"
                              onClick={() => router.push(`/dashboard/credentials?highlight=${agent.createdBySdkTokenId}#sdk-tokens`)}
                            >
                              <KeyRound className="h-3 w-3 mr-1" />
                              View SDK Token
                            </Button>
                          )}
                          {agent.createdByApiKeyId && (
                            <Button
                              variant="link"
                              size="sm"
                              className="p-0 h-auto text-xs text-warning-text justify-start"
                              onClick={() => router.push(`/dashboard/credentials?highlight=${agent.createdByApiKeyId}#api-keys`)}
                            >
                              <KeyRound className="h-3 w-3 mr-1" />
                              View API Key
                            </Button>
                          )}
                        </div>
                      ) : (
                        <span className="text-muted-foreground">System</span>
                      )}
                    </span>
                  </div>
                  {agent.updatedByName && (
                    <>
                      <Separator />
                      <div className="grid grid-cols-3 items-center gap-4">
                        <span className="text-sm font-medium text-muted-foreground">
                          Last Updated By:
                        </span>
                        <span className="col-span-2 text-sm">
                          <div className="flex flex-col gap-1">
                            {agent.updatedByName && (
                              <span className="font-medium">{agent.updatedByName}</span>
                            )}
                            {agent.updatedByEmail && (
                              <span className="text-muted-foreground">{agent.updatedByEmail}</span>
                            )}
                          </div>
                        </span>
                      </div>
                    </>
                  )}
                  <Separator />
                  <div className="grid grid-cols-3 items-center gap-4">
                    <span className="text-sm font-medium text-muted-foreground">
                      Last Updated:
                    </span>
                    <span className="col-span-2 text-sm">
                      {new Date(agent.updatedAt).toLocaleString()}
                    </span>
                  </div>
                  <Separator />
                  <div className="grid grid-cols-3 items-center gap-4">
                    <span className="text-sm font-medium text-muted-foreground">
                      Organization ID:
                    </span>
                    <span className="col-span-2 text-sm font-mono">
                      {agent.organizationId}
                    </span>
                  </div>
                  {agent.metadata && Object.keys(agent.metadata).length > 0 && (
                    <>
                      <Separator />
                      <div className="grid grid-cols-3 items-start gap-4">
                        <span className="text-sm font-medium text-muted-foreground">
                          Metadata:
                        </span>
                        <div className="col-span-2">
                          <div className="flex flex-wrap gap-2">
                            {Object.entries(agent.metadata).map(([key, value]) => (
                              <Badge key={key} variant="outline" className="text-xs">
                                <span className="font-medium">{key}:</span>
                                <span className="ml-1">{typeof value === 'object' ? JSON.stringify(value) : String(value)}</span>
                              </Badge>
                            ))}
                          </div>
                        </div>
                      </div>
                    </>
                  )}
                </div>
              </CardContent>
            </Card>
          </section>
          <section id={agentDetailSectionId("trust")} aria-label="Trust score" className="scroll-mt-4 space-y-4">
            <DriftScoreCard agentId={agent.id} />
            <TrustScoreBreakdown
              agentId={agent.id}
              userRole={userRole}
              onTrustScoreUpdate={(newScore) => {
                // Update the agent's displayed trust score for consistency
                setAgent(prev => prev ? { ...prev, trustScore: newScore } : null);
              }}
            />
          </section>
          <section id={agentDetailSectionId("activity")} aria-label="Recent activity" className="scroll-mt-4 space-y-4">
            <Card>
              <CardHeader>
                <CardTitle className="flex items-center gap-2">
                  <Activity className="h-5 w-5" />
                  Activity Timeline
                </CardTitle>
                <CardDescription>
                  Unified view of trust score changes, security alerts, verifications, and agent actions
                </CardDescription>
              </CardHeader>
              <CardContent>
                {/* Unified Timeline */}
                {(() => {
                  // Combine all events into a unified timeline
                  const timelineEvents: Array<{
                    id: string;
                    type: 'alert' | 'trust_change' | 'verification' | 'action';
                    timestamp: Date;
                    title: string;
                    description: string;
                    severity?: string;
                    icon: 'alert' | 'trust_up' | 'trust_down' | 'verification' | 'action';
                    badge?: { text: string; variant: 'default' | 'secondary' | 'outline' | 'destructive' };
                    metadata?: Record<string, any>;
                    refusal?: RefusedCall | null;
                    // The purpose the agent declared for the call, when the
                    // deployment stores it. The agent's own text: rendered as
                    // text only, never as markup.
                    declaredPurpose?: string;
                  }> = [];

                  // Add alerts
                  agentAlerts.forEach((alert: any) => {
                    timelineEvents.push({
                      id: `alert-${alert.id}`,
                      type: 'alert',
                      timestamp: new Date(alert.createdAt),
                      title: alert.title,
                      description: alert.description,
                      severity: alert.severity,
                      icon: 'alert',
                      badge: {
                        text: alert.severity?.toUpperCase() || 'ALERT',
                        variant: alert.severity === 'critical' || alert.severity === 'high' ? 'destructive' :
                                 alert.severity === 'warning' ? 'secondary' : 'outline'
                      },
                      metadata: alert.metadata
                    });
                  });

                  // Add trust score changes
                  trustScoreHistory.forEach((change: any, idx: number) => {
                    const prevScore = idx < trustScoreHistory.length - 1
                      ? trustScoreHistory[idx + 1]?.trustScore
                      : null;
                    const currentScore = change.trustScore;
                    const isIncrease = prevScore !== null && currentScore > prevScore;
                    const isDecrease = prevScore !== null && currentScore < prevScore;
                    const scoreDiff = prevScore !== null ? String(Math.round((currentScore - prevScore) * 100)) : null;

                    timelineEvents.push({
                      id: `trust-${change.timestamp}-${idx}`,
                      type: 'trust_change',
                      timestamp: new Date(change.timestamp),
                      title: `Trust Score ${isIncrease ? 'Increased' : isDecrease ? 'Decreased' : 'Updated'}`,
                      description: scoreDiff
                        ? `${isDecrease ? '' : '+'}${scoreDiff}% → Now at ${Math.round(currentScore * 100)}%${change.reason ? `: ${change.reason}` : ''}`
                        : `Trust score is ${Math.round(currentScore * 100)}%${change.reason ? `: ${change.reason}` : ''}`,
                      icon: isDecrease ? 'trust_down' : isIncrease ? 'trust_up' : 'trust_up',
                      badge: {
                        text: `${(currentScore * 100).toFixed(0)}%`,
                        variant: currentScore >= 0.7 ? 'default' : currentScore >= 0.4 ? 'secondary' : 'destructive'
                      }
                    });
                  });

                  // Add verification events
                  events.forEach((ev: any) => {
                    timelineEvents.push({
                      id: `verification-${ev.id}`,
                      type: 'verification',
                      timestamp: new Date(ev.startedAt),
                      title: `Verification: ${ev.verificationType?.replace(/_/g, ' ') || 'Check'}`,
                      description: `Status: ${ev.status}`,
                      icon: 'verification',
                      badge: {
                        text: ev.status,
                        variant: ev.status === 'passed' || ev.status === 'success' ? 'default' :
                                 ev.status === 'failed' ? 'destructive' : 'secondary'
                      }
                    });
                  });

                  // Add agent actions
                  agentActivity.forEach((activity: any) => {
                    const meta = activity.metadata || {};
                    const riskLevel = meta.riskLevel || 'unknown';
                    const resource = meta.resource || activity.resourceType || 'unknown';
                    const wasApproved = meta.autoApproved;
                    const trustScore = meta.trustScore ? `${(meta.trustScore * 100).toFixed(0)}%` : null;

                    // Build a detailed description
                    let description = `Resource: ${resource}`;
                    if (riskLevel !== 'unknown') {
                      description += ` • Risk: ${riskLevel}`;
                    }
                    if (trustScore) {
                      description += ` • Trust: ${trustScore}`;
                    }
                    if (wasApproved !== undefined) {
                      description += wasApproved ? ' • Auto-approved' : ' • Denied';
                    }

                    timelineEvents.push({
                      id: `action-${activity.id}`,
                      type: 'action',
                      timestamp: new Date(activity.timestamp),
                      title: activity.action?.replace(/_/g, ' ').replace(/:/g, ':') || 'Action',
                      description,
                      icon: 'action',
                      badge: {
                        text: riskLevel,
                        variant: riskLevel === 'high' || riskLevel === 'critical' ? 'destructive' :
                                 riskLevel === 'medium' ? 'secondary' : 'outline'
                      },
                      metadata: meta,
                      refusal: refusedCallFinding(activity, agent.id),
                      declaredPurpose:
                        typeof meta.declaredPurpose === 'string' && meta.declaredPurpose !== ''
                          ? meta.declaredPurpose
                          : undefined
                    });
                  });

                  // Sort by timestamp (newest first)
                  timelineEvents.sort((a, b) => b.timestamp.getTime() - a.timestamp.getTime());

                  const hasEvents = timelineEvents.length > 0;

                  if (!hasEvents) {
                    return (
                      <div className="text-center py-12">
                        <Activity className="h-12 w-12 text-muted-foreground mx-auto mb-4" />
                        <p className="text-muted-foreground">No activity recorded for this agent yet.</p>
                        <p className="text-sm text-muted-foreground mt-2">
                          Activities will appear here when the agent performs actions or security events occur.
                        </p>
                      </div>
                    );
                  }

                  return (
                    <div className="space-y-4">
                      {/* Summary Cards */}
                      <div className="grid grid-cols-4 gap-4 mb-6">
                        <div className="p-3 rounded-lg border bg-card">
                          <div className="flex items-center gap-2 text-muted-foreground text-xs mb-1">
                            <Bell className="h-3 w-3" />
                            Alerts
                          </div>
                          <div className="text-2xl font-bold">{agentAlerts.length}</div>
                        </div>
                        <div className="p-3 rounded-lg border bg-card">
                          <div className="flex items-center gap-2 text-muted-foreground text-xs mb-1">
                            <TrendingDown className="h-3 w-3" />
                            Trust Changes
                          </div>
                          <div className="text-2xl font-bold">{trustScoreHistory.length}</div>
                        </div>
                        <div className="p-3 rounded-lg border bg-card">
                          <div className="flex items-center gap-2 text-muted-foreground text-xs mb-1">
                            <Shield className="h-3 w-3" />
                            Verifications
                          </div>
                          <div className="text-2xl font-bold">{events.length}</div>
                        </div>
                        <div className="p-3 rounded-lg border bg-card">
                          <div className="flex items-center gap-2 text-muted-foreground text-xs mb-1">
                            <Bot className="h-3 w-3" />
                            Performed Actions
                          </div>
                          <div className="text-2xl font-bold">{agentActivity.length}</div>
                        </div>
                      </div>

                      {/* Timeline */}
                      <div className="relative">
                        <div className="absolute left-4 top-0 bottom-0 w-0.5 bg-border" />
                        <div className="space-y-4">
                          {timelineEvents.slice(0, activityPage * ACTIVITY_PAGE_SIZE).map((event) => (
                            <div key={event.id} className="relative pl-10">
                              {/* Timeline dot */}
                              <div className={`absolute left-2.5 w-3 h-3 rounded-full border-2 bg-background ${
                                event.type === 'alert' ? 'border-danger' :
                                event.icon === 'trust_down' ? 'border-warning' :
                                event.icon === 'trust_up' ? 'border-success' :
                                event.type === 'verification' ? 'border-brand' :
                                'border-stroke'
                              }`} />

                              {/* Event card: outlined, not filled, so the badge tint sits on the card */}
                              <div className={`p-3 rounded-lg border ${
                                event.type === 'alert' ? 'border-danger-border' :
                                event.icon === 'trust_down' ? 'border-warning-border' :
                                event.icon === 'trust_up' ? 'border-success-border' :
                                'border-divider'
                              }`}>
                                <div className="flex items-start justify-between gap-4">
                                  <div className="flex items-start gap-3">
                                    {/* Icon */}
                                    <div className={`mt-0.5 ${
                                      event.type === 'alert' ? 'text-danger-text' :
                                      event.icon === 'trust_down' ? 'text-warning-text' :
                                      event.icon === 'trust_up' ? 'text-success-text' :
                                      event.type === 'verification' ? 'text-brand-text' :
                                      'text-ink-secondary'
                                    }`}>
                                      {event.type === 'alert' && <AlertTriangle className="h-4 w-4" />}
                                      {event.icon === 'trust_down' && <TrendingDown className="h-4 w-4" />}
                                      {event.icon === 'trust_up' && event.type === 'trust_change' && <TrendingUp className="h-4 w-4" />}
                                      {event.type === 'verification' && <Shield className="h-4 w-4" />}
                                      {event.type === 'action' && <Bot className="h-4 w-4" />}
                                    </div>
                                    <div className="min-w-0">
                                      <div className="font-medium text-sm">{event.title}</div>
                                      <div className="text-sm text-muted-foreground">{event.description}</div>
                                      {event.declaredPurpose !== undefined && (
                                        <div className="text-sm text-muted-foreground break-words" data-testid="declared-purpose">
                                          Declared purpose (the agent&apos;s own statement, not verified by AIM):{' '}
                                          <span>{event.declaredPurpose}</span>
                                        </div>
                                      )}
                                      <div className="text-xs text-muted-foreground mt-1">
                                        {event.timestamp.toLocaleString()}
                                      </div>
                                    </div>
                                  </div>
                                  {event.badge && (
                                    <Badge variant={event.badge.variant} className="text-xs whitespace-nowrap">
                                      {event.badge.text}
                                    </Badge>
                                  )}
                                </div>
                                {/* Below the title row, at the card's full width: beside the badge the
                                    finding had a column about 120px wide on a phone, too narrow to read. */}
                                {event.refusal && (
                                  <RefusedCallFinding finding={event.refusal} showAdminLinks={userRole === "admin"} />
                                )}
                              </div>
                            </div>
                          ))}
                        </div>
                      </div>

                      {timelineEvents.length > 0 && (
                        <div className="flex items-center justify-between pt-4 border-t">
                          <div className="text-sm text-muted-foreground">
                            Showing {Math.min(activityPage * ACTIVITY_PAGE_SIZE, timelineEvents.length)} of {timelineEvents.length} events
                          </div>
                          <div className="flex items-center gap-2">
                            {activityPage > 1 && (
                              <Button
                                variant="outline"
                                size="sm"
                                onClick={() => setActivityPage(1)}
                              >
                                Show Less
                              </Button>
                            )}
                            {activityPage * ACTIVITY_PAGE_SIZE < timelineEvents.length && (
                              <Button
                                variant="outline"
                                size="sm"
                                onClick={() => setActivityPage(activityPage + 1)}
                              >
                                Load More ({Math.min(ACTIVITY_PAGE_SIZE, timelineEvents.length - activityPage * ACTIVITY_PAGE_SIZE)} more)
                              </Button>
                            )}
                          </div>
                        </div>
                      )}
                    </div>
                  );
                })()}
              </CardContent>
            </Card>
          </section>
        </TabsContent>

        <TabsContent value="connections" className="space-y-4">
          <section id={agentDetailSectionId("mcp-servers")} aria-label="MCP servers" className="scroll-mt-4 space-y-4">
            <Card>
              <CardHeader>
                <CardTitle>MCP server connections</CardTitle>
                <CardDescription>
                  Manage which MCP servers this agent can communicate with. Shows both manually connected servers and auto-detected servers from SDK runtime.
                </CardDescription>
              </CardHeader>
              <CardContent className="space-y-6">
                {/* Manually Connected Servers */}
                {connectedMCPServers.length > 0 && (
                  <div>
                    <h3 className="text-sm font-semibold mb-3 text-muted-foreground">Manually connected</h3>
                    <MCPServerList
                      agentId={agent.id}
                      mcpServers={connectedMCPServers}
                      serverDetails={connectedMCPServerDetails.map(server => ({
                        name: server.name,
                        id: server.id,
                        capabilities: server.capabilities,
                        url: server.url
                      }))}
                      serverNameToId={serverNameToId}
                      onUpdate={handleRefresh}
                      showBulkActions={true}
                    />
                  </div>
                )}

                {/* Auto-Detected Servers */}
                {detectedMCPs.length > 0 && (
                  <div>
                    <h3 className="text-sm font-semibold mb-3 text-muted-foreground">Auto-detected by SDK</h3>
                    <div className="grid gap-3">
                      {detectedMCPs.map((detection: any) => (
                        <div key={detection.name} className="p-4 rounded-lg border bg-card">
                          <div className="flex items-center justify-between gap-4 mb-2">
                            <div className="flex-1 min-w-0">
                              <h4 className="font-semibold text-sm truncate">{detection.name}</h4>
                            </div>
                            <div className="flex items-center gap-2 flex-shrink-0">
                              <Badge variant="secondary" className="text-xs whitespace-nowrap">
                                {Math.round(detection.confidenceScore)}% confidence
                              </Badge>
                              {detection.detectedBy && detection.detectedBy.length > 0 && (
                                <Badge variant="outline" className="text-xs whitespace-nowrap min-w-[90px] justify-center">
                                  {detection.detectedBy[0].replace(/_/g, ' ')}
                                </Badge>
                              )}
                            </div>
                          </div>
                          <p className="text-xs text-muted-foreground">
                            Detected via SDK runtime monitoring
                            {detection.lastSeen && ` • Last seen ${new Date(detection.lastSeen).toLocaleString()}`}
                          </p>
                        </div>
                      ))}
                    </div>
                  </div>
                )}

                {/* Empty State */}
                {connectedMCPServers.length === 0 && detectedMCPs.length === 0 && (
                  <div className="text-center py-12 px-4">
                    <div className="inline-flex items-center justify-center w-16 h-16 rounded-full bg-muted mb-4">
                      <ExternalLink className="h-8 w-8 text-muted-foreground" />
                    </div>
                    <h3 className="text-xl font-semibold mb-2">No MCP servers detected</h3>
                    <p className="text-sm text-muted-foreground max-w-md mx-auto mb-6">
                      This agent has no MCP servers connected or detected. Use the buttons above to add servers manually or install the AIM SDK to enable auto-detection.
                    </p>
                  </div>
                )}
              </CardContent>
            </Card>
          </section>
          <section id={agentDetailSectionId("capabilities")} aria-label="Capabilities" className="scroll-mt-4 space-y-4">
            <AgentCapabilities
              agentId={agent.id}
              agentCapabilities={agent.capabilities}
            />
          </section>
        </TabsContent>

        <TabsContent value="security" className="space-y-4">
          <section id={agentDetailSectionId("violations")} aria-label="Violations" className="scroll-mt-4 space-y-4">
            <ViolationsTab agentId={agent.id} />
          </section>
          <section id={agentDetailSectionId("key-vault")} aria-label="Identity and signing" className="scroll-mt-4 space-y-4">
            <KeyVaultTab agentId={agent.id} canManage={canManage} />
          </section>
        </TabsContent>

        <TabsContent value="access" className="space-y-4">
          <section id={agentDetailSectionId("api-keys")} aria-label="API keys" className="scroll-mt-4 space-y-4">
            <APIKeysTab agentId={agent.id} />
          </section>
          <section id={agentDetailSectionId("tags")} aria-label="Tags" className="scroll-mt-4 space-y-4">
            <AgentTagsTab agentId={agent.id} />
          </section>
        </TabsContent>
      </Tabs>

      {/* Edit Modal */}
      <RegisterAgentModal
        isOpen={showEditModal}
        onClose={() => setShowEditModal(false)}
        onSuccess={() => {
          setShowEditModal(false);
          handleRefresh();
        }}
        editMode={true}
        initialData={agent as any}
      />

      <DeleteAgentDialog
        agent={{ id: agent.id, name: agent.displayName || agent.name }}
        open={showDeleteConfirm}
        onOpenChange={setShowDeleteConfirm}
        onDeleted={(deleted) => {
          setShowDeleteConfirm(false);
          rememberAgentDeleted(deleted.name);
          router.push("/dashboard/agents");
        }}
      />

      <DetectMCPServersDialog
        agent={agent}
        open={showDetectDialog}
        onOpenChange={setShowDetectDialog}
        onDetected={handleRefresh}
      />

      {/* Suspend Confirmation Dialog */}
      <AlertDialog open={showSuspendConfirm} onOpenChange={setShowSuspendConfirm}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Suspend agent</AlertDialogTitle>
            <AlertDialogDescription>
              This will temporarily suspend the agent "{agent.name}". The agent
              will be unable to authenticate or perform actions until
              reactivated. You can reactivate this agent at any time.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction
              onClick={handleSuspend}
              className="rounded-pill bg-warning text-warning-foreground hover:opacity-90"
            >
              {suspending ? "Suspending..." : "Suspend"}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
    </AuthGuard>
  );
}
