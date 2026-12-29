"use client";

import { Suspense, useEffect, useState, useMemo, type MouseEvent } from "react";
import { decodeJwtPayload } from "@/lib/jwt-payload";
import { useDebounce } from "@/hooks/use-debounce";
import { useRouter, useSearchParams } from "next/navigation";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Badge } from "@/components/ui/badge";
import { Input } from "@/components/ui/input";
import {
  Search,
  Check,
  X,
  Clock,
  Shield,
  AlertCircle,
  CheckCircle2,
  XCircle,
  Eye,
} from "lucide-react";
import { api } from "@/lib/api";
import { formatDate } from "@/lib/date-utils";
import { Skeleton } from "@/components/ui/skeleton";
import { AuthGuard } from "@/components/auth-guard";
import { eventEmitter, Events } from "@/lib/events";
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
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { RecordPathRefusalAlert } from "@/components/ui/record-path-refusal-alert";
import { recordPathRefusal, type RecordPathRefusal } from "@/lib/record-path-refusal";

interface CapabilityRequest {
  id: string;
  agentId: string;
  agentName: string;
  agentDisplayName: string;
  capabilityType: string;
  reason: string;
  metadata?: Record<string, any>; // Additional context provided with the request
  status: "pending" | "approved" | "rejected";
  requestedBy: string;
  requestedByEmail: string;
  reviewedBy?: string;
  reviewedByEmail?: string;
  requestedAt: string;
  reviewedAt?: string;
}

const statusColors = {
  pending: "bg-yellow-100 text-yellow-800 border-yellow-200",
  approved: "bg-green-100 text-green-800 border-green-200",
  rejected: "bg-red-100 text-red-800 border-red-200",
};

const statusIcons = {
  pending: Clock,
  approved: CheckCircle2,
  rejected: XCircle,
};

export default function CapabilityRequestsPage() {
  return (
    <Suspense fallback={null}>
      <CapabilityRequests />
    </Suspense>
  );
}

function CapabilityRequests() {
  const router = useRouter();
  // /dashboard/admin/capability-requests?id=<request id> (the security page's Review link)
  // names one request: it is listed first and marked. The value is only ever compared with
  // the ids the server returned, so an id no request has changes nothing.
  const linkedId = useSearchParams().get("id");
  const [authChecked, setAuthChecked] = useState(false);
  const [role, setRole] = useState<"admin" | "manager" | "member" | "viewer">(
    "viewer"
  );

  // Admin-only guard
  useEffect(() => {
    try {
      const token = api.getToken?.();
      if (!token) {
        router.replace("/auth/login");
        return;
      }
      const payload = decodeJwtPayload(token);
      if (!payload) throw new Error("token payload is not decodable");
      const userRole = (payload.role as any) || "viewer";
      setRole(userRole);
      if (userRole !== "admin") {
        router.replace("/dashboard");
        return;
      }
      setAuthChecked(true);
    } catch {
      router.replace("/auth/login");
    }
  }, [router]);
  const [requests, setRequests] = useState<CapabilityRequest[]>([]);
  const [loading, setLoading] = useState(true);
  const [searchQuery, setSearchQuery] = useState("");
  const [filterStatus, setFilterStatus] = useState<string>("all");

  // Debounce search input for better performance
  const debouncedSearchQuery = useDebounce(searchQuery, 300);
  const [confirmOpen, setConfirmOpen] = useState(false);
  const [pendingAction, setPendingAction] = useState<{
    type: "approve" | "reject";
    request: CapabilityRequest | null;
  }>({ type: "approve", request: null });
  const [actionLoading, setActionLoading] = useState(false);
  const [feedback, setFeedback] = useState<
    { type: "success" | "error"; message: string } | null
  >(null);
  const [recordRefusal, setRecordRefusal] = useState<RecordPathRefusal | null>(null);
  const [enforcementMode, setEnforcementMode] = useState<"strict" | "monitoring">("monitoring");

  useEffect(() => {
    fetchRequests();
    // Fetch enforcement mode to show warning banner
    api.getEnforcementSettings()
      .then((settings) => setEnforcementMode(settings.enforcementMode))
      .catch(() => setEnforcementMode("monitoring"));
  }, []);

  const fetchRequests = async () => {
    try {
      const data = await api.getCapabilityRequests();
      setRequests(data || []);
    } catch (error) {
      console.error("Failed to fetch capability requests:", error);
      setRequests([]);
    } finally {
      setLoading(false);
    }
  };

  const handleActionClick = (
    request: CapabilityRequest,
    type: "approve" | "reject"
  ) => {
    setPendingAction({ type, request });
    setRecordRefusal(null);
    setConfirmOpen(true);
  };

  const resetModalState = () => {
    setConfirmOpen(false);
    setActionLoading(false);
    setPendingAction({ type: "approve", request: null });
    setRecordRefusal(null);
  };

  const handleConfirmAction = async (e: MouseEvent<HTMLButtonElement>) => {
    // The action closes the dialog by default; it closes only once the server answers.
    e.preventDefault();
    if (!pendingAction.request || actionLoading) {
      return;
    }

    setActionLoading(true);
    setFeedback(null);
    setRecordRefusal(null);

    try {
      if (pendingAction.type === "approve") {
        await api.approveCapabilityRequest(pendingAction.request.id);
        eventEmitter.emit(Events.CAPABILITY_REQUEST_APPROVED);
        setFeedback({
          type: "success",
          message: `Capability request for ${pendingAction.request.agentDisplayName} approved.`,
        });
      } else {
        await api.rejectCapabilityRequest(pendingAction.request.id);
        eventEmitter.emit(Events.CAPABILITY_REQUEST_REJECTED);
        setFeedback({
          type: "success",
          message: `Capability request for ${pendingAction.request.agentDisplayName} rejected.`,
        });
      }

      await fetchRequests();
      resetModalState();
    } catch (error) {
      console.error("Failed to process request:", error);
      // A decision the server refused because its audit record could not be written is
      // stated once, inside the dialog where it was taken, with when to try again.
      const refusal = recordPathRefusal(error, `${pendingAction.type} this capability request`);
      if (refusal) {
        setRecordRefusal(refusal);
        setActionLoading(false);
        return;
      }
      // Any other failure closes the dialog and is shown on the page.
      resetModalState();
      setFeedback({
        type: "error",
        message: `Failed to ${
          pendingAction.type === "approve" ? "approve" : "reject"
        } capability request: ${(error as Error).message}`,
      });
    }
  };

  // Memoized filtered requests for better performance
  const filteredRequests = useMemo(() => {
    const query = debouncedSearchQuery.toLowerCase();
    const matching = requests.filter((request) => {
      const matchesSearch =
        (request.agentName || "").toLowerCase().includes(query) ||
        (request.agentDisplayName || "").toLowerCase().includes(query) ||
        (request.capabilityType || "").toLowerCase().includes(query) ||
        (request.requestedByEmail || "").toLowerCase().includes(query);

      const matchesStatus =
        filterStatus === "all" || request.status === filterStatus;

      return matchesSearch && matchesStatus;
    });
    // The request the address names goes first; the rest keep the server's order.
    return [
      ...matching.filter((request) => request.id === linkedId),
      ...matching.filter((request) => request.id !== linkedId),
    ];
  }, [requests, debouncedSearchQuery, filterStatus, linkedId]);

  // Memoized counts for better performance
  const { pendingCount, approvedCount, rejectedCount } = useMemo(() => ({
    pendingCount: requests.filter((r) => r.status === "pending").length,
    approvedCount: requests.filter((r) => r.status === "approved").length,
    rejectedCount: requests.filter((r) => r.status === "rejected").length,
  }), [requests]);

  if (loading) {
    return (
      <div className="space-y-6">
        <div className="space-y-2">
          <Skeleton className="h-9 w-56" />
          <Skeleton className="h-4 w-96" />
        </div>
        <div className="grid gap-4 md:grid-cols-3">
          {[...Array(3)].map((_, i) => (
            <Card key={i}>
              <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
                <Skeleton className="h-4 w-32" />
                <Skeleton className="h-4 w-4" />
              </CardHeader>
              <CardContent>
                <Skeleton className="h-8 w-16 mb-2" />
                <Skeleton className="h-3 w-24" />
              </CardContent>
            </Card>
          ))}
        </div>
        <Card>
          <CardHeader>
            <div className="flex items-center justify-between">
              <Skeleton className="h-6 w-48" />
              <div className="flex items-center gap-2">
                <Skeleton className="h-10 flex-1 w-64" />
                <Skeleton className="h-10 w-32" />
              </div>
            </div>
          </CardHeader>
          <CardContent className="space-y-4">
            {[...Array(4)].map((_, i) => (
              <div
                key={i}
                className="flex items-start justify-between p-4 border border-gray-200 rounded-lg"
              >
                <div className="flex-1 space-y-3">
                  <div className="flex items-center gap-2">
                    <Skeleton className="h-5 w-24 rounded-full" />
                    <Skeleton className="h-5 w-40" />
                  </div>
                  <Skeleton className="h-4 w-full" />
                  <div className="flex items-center gap-4">
                    <Skeleton className="h-3 w-32" />
                    <Skeleton className="h-3 w-32" />
                  </div>
                </div>
                <div className="flex items-center gap-2">
                  <Skeleton className="h-9 w-20" />
                  <Skeleton className="h-9 w-20" />
                </div>
              </div>
            ))}
          </CardContent>
        </Card>
      </div>
    );
  }

  return (
    <AuthGuard>
      <div className="space-y-6">
        <div>
          <h1 className="text-3xl font-bold">Capability Requests</h1>
          <p className="text-muted-foreground mt-1">
            Review and approve agent capability expansion requests
          </p>
          <div className="mt-3 p-3 bg-blue-50 dark:bg-blue-950/20 border border-blue-200 dark:border-blue-800 rounded-md">
            <p className="text-sm text-blue-900 dark:text-blue-200">
              <strong>Auto-Grant Architecture:</strong> Initial capabilities are
              automatically granted during agent registration. This page handles
              requests for <strong>additional capabilities</strong> after
              registration.
            </p>
          </div>
        </div>

        {feedback && (
          <Alert
            variant={feedback.type === "error" ? "destructive" : "default"}
            className="flex items-start gap-2"
          >
            <AlertTitle>
              {feedback.type === "error" ? "Action Failed" : "Action Complete"}
            </AlertTitle>
            <AlertDescription>{feedback.message}</AlertDescription>
          </Alert>
        )}

        {enforcementMode === "monitoring" && (
          <Alert className="border-blue-200 bg-blue-50 dark:border-blue-800 dark:bg-blue-900/20">
            <Eye className="h-4 w-4 text-blue-600" />
            <AlertTitle className="text-blue-700 dark:text-blue-300">Monitoring Mode Active</AlertTitle>
            <AlertDescription className="text-blue-600 dark:text-blue-400">
              All capability requests are being <strong>auto-approved</strong> because strict mode is disabled.
              To require manual approval for capability requests, enable{" "}
              <a href="/dashboard/admin/security-policies" className="underline font-medium hover:text-blue-800">
                Strict Mode
              </a>{" "}
              in Global Enforcement settings.
            </AlertDescription>
          </Alert>
        )}

        {/* Stats */}
        <div className="grid gap-4 md:grid-cols-4">
          <Card>
            <CardHeader className="pb-2">
              <CardTitle className="text-sm font-medium">
                Total Requests
              </CardTitle>
            </CardHeader>
            <CardContent>
              <div className="text-2xl font-bold">{requests.length}</div>
            </CardContent>
          </Card>
          <Card>
            <CardHeader className="pb-2">
              <CardTitle className="text-sm font-medium">
                Pending Review
              </CardTitle>
            </CardHeader>
            <CardContent>
              <div className="text-2xl font-bold text-yellow-600">
                {pendingCount}
              </div>
            </CardContent>
          </Card>
          <Card>
            <CardHeader className="pb-2">
              <CardTitle className="text-sm font-medium">Approved</CardTitle>
            </CardHeader>
            <CardContent>
              <div className="text-2xl font-bold text-green-600">
                {approvedCount}
              </div>
            </CardContent>
          </Card>
          <Card>
            <CardHeader className="pb-2">
              <CardTitle className="text-sm font-medium">Rejected</CardTitle>
            </CardHeader>
            <CardContent>
              <div className="text-2xl font-bold text-red-600">
                {rejectedCount}
              </div>
            </CardContent>
          </Card>
        </div>

        {/* Filters */}
        <Card>
          <CardHeader>
            <CardTitle>Search and Filter</CardTitle>
          </CardHeader>
          <CardContent className="flex gap-4">
            <div className="flex-1 relative">
              <Search className="absolute left-3 top-1/2 transform -translate-y-1/2 h-4 w-4 text-muted-foreground" />
              <Input
                placeholder="Search by agent name or capability..."
                value={searchQuery}
                onChange={(e) => setSearchQuery(e.target.value)}
                className="pl-10"
              />
            </div>
            <Select value={filterStatus} onValueChange={setFilterStatus}>
              <SelectTrigger className="w-[180px]">
                <SelectValue placeholder="Filter by status" />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="all">All Statuses</SelectItem>
                <SelectItem value="pending">Pending</SelectItem>
                <SelectItem value="approved">Approved</SelectItem>
                <SelectItem value="rejected">Rejected</SelectItem>
              </SelectContent>
            </Select>
          </CardContent>
        </Card>

        {/* Requests List */}
        <Card>
          <CardHeader>
            <CardTitle>Capability Requests ({filteredRequests.length})</CardTitle>
            <CardDescription>
              Review agent capability expansion requests and approve or reject
              them
            </CardDescription>
          </CardHeader>
          <CardContent>
            <div className="space-y-4">
              {filteredRequests.map((request) => {
                const StatusIcon = statusIcons[request.status] || Clock;
                const isPending = request.status === "pending";
                const isLinked = request.id === linkedId;

                return (
                  <div
                    key={request.id}
                    aria-current={isLinked ? "true" : undefined}
                    className={`flex items-center justify-between p-4 border rounded-lg hover:bg-accent/50 transition-colors${isLinked ? " ring-2 ring-brand" : ""}`}
                  >
                    <div className="flex items-center gap-4 flex-1">
                      <div className="h-10 w-10 rounded-full bg-gradient-to-br from-purple-500 to-pink-600 flex items-center justify-center text-white">
                        <Shield className="h-5 w-5" />
                      </div>

                      <div className="flex-1">
                        <div className="flex items-center gap-2">
                          <p className="font-medium">
                            {request.agentDisplayName}
                          </p>
                          <Badge variant="outline" className="text-xs">
                            {request.agentName}
                          </Badge>
                          <Badge
                            className={`text-xs ${statusColors[request.status]}`}
                          >
                            <StatusIcon className="h-3 w-3 mr-1" />
                            {request.status.charAt(0).toUpperCase() +
                              request.status.slice(1)}
                          </Badge>
                        </div>
                        <div className="flex items-center gap-2 mt-1">
                          <span className="text-sm font-mono bg-muted px-2 py-0.5 rounded">
                            {request.capabilityType}
                          </span>
                        </div>
                        <p className="text-sm text-muted-foreground mt-1">
                          <strong>Reason:</strong> {request.reason}
                        </p>
                        {request.metadata && Object.keys(request.metadata).length > 0 && (
                          <div className="flex items-center gap-2 mt-2">
                            <span className="text-xs text-muted-foreground font-medium">Metadata:</span>
                            <div className="flex flex-wrap gap-1">
                              {Object.entries(request.metadata).map(([key, value]) => (
                                <Badge key={key} variant="secondary" className="text-xs">
                                  {key}: {typeof value === 'object' ? JSON.stringify(value) : String(value)}
                                </Badge>
                              ))}
                            </div>
                          </div>
                        )}
                        <p className="text-xs text-muted-foreground mt-1">
                          Requested by {request.requestedByEmail} •{" "}
                          {formatDate(request.requestedAt)}
                        </p>
                      </div>
                    </div>

                    <div className="flex items-center gap-4">
                      {request.reviewedAt && !isPending && (
                        <div className="text-right text-xs text-muted-foreground">
                          <p>Reviewed by</p>
                          <p className="font-medium">
                            {request.reviewedByEmail}
                          </p>
                          <p>{formatDate(request.reviewedAt)}</p>
                        </div>
                      )}

                      {isPending && (
                        <div className="flex gap-2">
                          <Button
                            size="sm"
                            variant="default"
                            onClick={() => handleActionClick(request, "approve")}
                            className="bg-green-600 hover:bg-green-700"
                          >
                            <Check className="h-4 w-4 mr-1" />
                            Approve
                          </Button>
                          <Button
                            size="sm"
                            variant="destructive"
                            onClick={() => handleActionClick(request, "reject")}
                          >
                            <X className="h-4 w-4 mr-1" />
                            Reject
                          </Button>
                        </div>
                      )}
                    </div>
                  </div>
                );
              })}

              {filteredRequests.length === 0 && (
                <div className="text-center py-12 text-muted-foreground">
                  <AlertCircle className="h-12 w-12 mx-auto mb-4 opacity-50" />
                  <p className="text-xl font-medium">
                    No capability requests found
                  </p>
                  <p className="text-sm mt-1">
                    {searchQuery || filterStatus !== "all"
                      ? "Try adjusting your search or filter criteria"
                      : "Capability requests will appear here when agents request additional permissions"}
                  </p>
                </div>
              )}
            </div>
          </CardContent>
        </Card>
        <AlertDialog
          open={confirmOpen}
          onOpenChange={(open) => {
            // A decision in flight cannot be cancelled, so the dialog stays until it answers.
            if (!open && actionLoading) return;
            if (!open) {
              resetModalState();
            }
            setConfirmOpen(open);
          }}
        >
          <AlertDialogContent>
            <AlertDialogHeader>
              <AlertDialogTitle>
                {pendingAction.type === "approve"
                  ? "Approve Capability Request"
                  : "Reject Capability Request"}
              </AlertDialogTitle>
              <AlertDialogDescription>
                {pendingAction.request ? (
                  <>
                    You are about to{" "}
                    <strong>
                      {pendingAction.type === "approve" ? "approve" : "reject"}
                    </strong>{" "}
                    the capability request by{" "}
                    <strong>{pendingAction.request.agentDisplayName}</strong> for the
                    capability (<strong>{pendingAction.request.capabilityType}</strong>)
                    . This action cannot be undone.
                  </>
                ) : (
                  "Select a request to continue."
                )}
              </AlertDialogDescription>
            </AlertDialogHeader>
            <RecordPathRefusalAlert refusal={recordRefusal} />
            <AlertDialogFooter>
              <AlertDialogCancel disabled={actionLoading}>
                Cancel
              </AlertDialogCancel>
              {/* aria-disabled rather than disabled while the request runs: a disabled
                  button drops focus out of the dialog. */}
              <AlertDialogAction
                onClick={handleConfirmAction}
                aria-disabled={actionLoading || undefined}
                disabled={!pendingAction.request}
                className={
                  pendingAction.type === "reject"
                    ? "bg-red-600 hover:bg-red-700 focus:ring-red-600"
                    : "bg-green-600 hover:bg-green-700 focus:ring-green-600"
                }
              >
                {actionLoading
                  ? "Processing..."
                  : pendingAction.type === "approve"
                  ? "Confirm"
                  : "Decline"}
              </AlertDialogAction>
            </AlertDialogFooter>
          </AlertDialogContent>
        </AlertDialog>
      </div>
    </AuthGuard>
  );
}
