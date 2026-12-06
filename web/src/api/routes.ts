/**
 * One function per route in docs/api/http.md. They add nothing but the path,
 * the method, and the response type; policy lives in the features that call
 * them.
 */

import { request, requestEmpty } from "@/api/client";
import type { Connection } from "@/api/connection";
import type {
  Agent,
  AgentOverride,
  Agents,
  AuthStatus,
  CompactRequest,
  Computer,
  ContentDetail,
  CreateMCPServer,
  CreateModel,
  CreateProvider,
  ElicitationAnswer,
  Entry,
  GlobalInstructions,
  Halt,
  GuardHealth,
  ImageSources,
  HaltRequest,
  MCPPromptResult,
  MCPServer,
  MCPServerDetails,
  Model,
  ModelCall,
  ModelContext,
  NextPrediction,
  Models,
  OAuthCallback,
  PluginChanges,
  PluginToolSettingState,
  PostMessage,
  ProbeProvider,
  ProbeResponse,
  Project,
  ProjectInstructions,
  Projects,
  Provider,
  Providers,
  Run,
  RunCheckpoints,
  RestoreResult,
  RestoreTarget,
  RunStatus,
  SearchKey,
  SearchOutcome,
  SearchRequest,
  SearchStatus,
  Session,
  SessionOutline,
  Settings,
  SettingsState,
  SignIn,
  SystemStatus,
  TestModel,
  TestModelResult,
  UpdateMCPServer,
  UpdatePluginTool,
  UpdateModel,
  UpdateProvider,
  UpdateSession,
  WithheldPage,
  EditMemoryRequest,
  InboxCount,
  InboxListQuery,
  InboxPage,
  TripwireCounts,
  TripwireEntries,
  TripwireEntry,
  Memory,
  MemoryListQuery,
  MemoryPage,
  RejectMemoryRequest,
  Skill,
  SkillInstall,
  SkillList,
} from "@/api/types";

/** getHome reads the home session with the entry its head points at. */
export function getHome(): Promise<{ session: Session; head?: Entry }> {
  return request<{ session: Session; head?: Entry }>("/api/home");
}

/** listSessions lists every session, oldest first: chats, computer sessions, home and subagents. */
export async function listSessions(signal?: AbortSignal): Promise<Session[]> {
  const body = await request<{ sessions: Session[] }>("/api/sessions", { signal });
  return body.sessions;
}

/** listProjects lists the projects, by slug. */
export async function listProjects(signal?: AbortSignal): Promise<Project[]> {
  const body = await request<Projects>("/api/projects", { signal });
  return body.projects;
}

/** getProject reads a project's metadata. */
export function getProject(id: string, signal?: AbortSignal): Promise<Project> {
  return request<Project>(`/api/projects/${encodeURIComponent(id)}`, { signal });
}

/** getProjectInstructions reads the user's project instructions. */
export function getProjectInstructions(
  id: string,
  signal?: AbortSignal,
): Promise<ProjectInstructions> {
  return request<ProjectInstructions>(`/api/projects/${encodeURIComponent(id)}/instructions`, {
    signal,
  });
}

/** putProjectInstructions replaces the user's project instructions. */
export function putProjectInstructions(
  id: string,
  input: ProjectInstructions,
): Promise<ProjectInstructions> {
  return request<ProjectInstructions>(`/api/projects/${encodeURIComponent(id)}/instructions`, {
    method: "PUT",
    body: input,
  });
}

/** listComputers lists the computers, oldest first. */
export async function listComputers(signal?: AbortSignal): Promise<Computer[]> {
  const body = await request<{ computers: Computer[] }>("/api/computers", { signal });
  return body.computers;
}

/** getSession reads a session with the entry its head points at. */
export function getSession(
  id: string,
  signal?: AbortSignal,
): Promise<{ session: Session; head?: Entry }> {
  return request<{ session: Session; head?: Entry }>(`/api/sessions/${encodeURIComponent(id)}`, {
    signal,
  });
}

/** getSessionEntries reads a page in session write order. */
export function getSessionEntries(
  id: string,
  before?: string,
  signal?: AbortSignal,
): Promise<{ session_id: string; entries: Entry[]; next_before?: string }> {
  return request(`/api/sessions/${encodeURIComponent(id)}/entries`, { query: { before }, signal });
}

/** updateSession renames, pins, or archives a session. */
export function updateSession(id: string, input: UpdateSession): Promise<Session> {
  return request<Session>(`/api/sessions/${encodeURIComponent(id)}`, {
    method: "PATCH",
    body: input,
  });
}

/** getSessionOutline reads the whole tree without payloads. */
export function getSessionOutline(id: string, signal?: AbortSignal): Promise<SessionOutline> {
  return request<SessionOutline>(`/api/sessions/${encodeURIComponent(id)}/outline`, { signal });
}

/** getImageSources says where each host first appeared in a session. */
export function getImageSources(
  id: string,
  hosts: string[],
  signal?: AbortSignal,
): Promise<ImageSources> {
  const query = hosts.map((h) => `host=${encodeURIComponent(h)}`).join("&");
  return request<ImageSources>(`/api/sessions/${encodeURIComponent(id)}/image-sources?${query}`, {
    signal,
  });
}

/** setSessionHead moves the head so the next run continues from an entry. */
export function setSessionHead(id: string, entryId: string): Promise<Session> {
  return request<Session>(`/api/sessions/${encodeURIComponent(id)}/head`, {
    method: "POST",
    body: { entry_id: entryId },
  });
}

/** postMessage starts, steers, or queues a follow-up for a session's run. */
export function postMessage(id: string, input: PostMessage): Promise<Run> {
  return request<Run>(`/api/sessions/${encodeURIComponent(id)}/messages`, {
    method: "POST",
    body: input,
  });
}

/** getRunStatus reads what the session is doing and what waits for it. */
export function getRunStatus(id: string, signal?: AbortSignal): Promise<RunStatus> {
  return request<RunStatus>(`/api/sessions/${encodeURIComponent(id)}/run`, { signal });
}

/**
 * compactSession summarizes the older part of a session's conversation, as a
 * run of its own that the event stream reports on.
 */
export function compactSession(id: string, input: CompactRequest): Promise<Run> {
  return request<Run>(`/api/sessions/${encodeURIComponent(id)}/compact`, {
    method: "POST",
    body: input,
  });
}

/** cancelSubagent stops a subagent's assignment and returns it as it ended. */
export function cancelSubagent(id: string): Promise<Session> {
  return request<Session>(`/api/sessions/${encodeURIComponent(id)}/cancel`, { method: "POST" });
}

/** runCheckpoints lists the commits of a run's project tree, and whether it can be restored. */
export function runCheckpoints(id: string, signal?: AbortSignal): Promise<RunCheckpoints> {
  return request<RunCheckpoints>(`/api/runs/${encodeURIComponent(id)}/checkpoints`, { signal });
}

/** restoreRun puts the run's project tree back as it was when the run started. 409: the run is going. */
export function restoreRun(id: string, target: RestoreTarget): Promise<RestoreResult> {
  return request<RestoreResult>(`/api/runs/${encodeURIComponent(id)}/restore`, {
    method: "POST",
    body: { target },
  });
}

/** abortRun cancels a run and waits for it to stop. */
export function abortRun(id: string): Promise<Run> {
  return request<Run>(`/api/runs/${encodeURIComponent(id)}/abort`, { method: "POST" });
}

/** answerQuestion delivers the answer an `ask_user` call is blocked on. */
export function answerQuestion(id: string, answer: string): Promise<void> {
  return requestEmpty(`/api/questions/${encodeURIComponent(id)}/answer`, {
    method: "POST",
    body: { answer },
  });
}

/**
 * getSessionPrediction asks what the session's next request is expected to
 * cost and how that is known, as a run that names `model` ("" for none)
 * would send it, without the request itself.
 */
export function getSessionPrediction(
  id: string,
  model: string,
  signal?: AbortSignal,
): Promise<NextPrediction> {
  return request<NextPrediction>(`/api/sessions/${encodeURIComponent(id)}/prediction`, {
    query: { model: model === "" ? undefined : model },
    signal,
  });
}

/** getSessionContext previews the next model request. */
export function getSessionContext(
  id: string,
  model: string,
  signal?: AbortSignal,
): Promise<ModelContext> {
  return request<ModelContext>(`/api/sessions/${encodeURIComponent(id)}/context`, {
    query: { model: model || undefined },
    signal,
  });
}

/** listSessionCalls lists recorded calls in order. */
export async function listSessionCalls(id: string, signal?: AbortSignal): Promise<ModelCall[]> {
  const body = await request<{ calls: ModelCall[] | null }>(
    `/api/sessions/${encodeURIComponent(id)}/calls`,
    { signal },
  );
  return body.calls ?? [];
}

/** getSessionCall reads a recorded request. */
export function getSessionCall(
  id: string,
  callId: string,
  signal?: AbortSignal,
): Promise<ModelContext> {
  return request<ModelContext>(
    `/api/sessions/${encodeURIComponent(id)}/calls/${encodeURIComponent(callId)}`,
    { signal },
  );
}

/** listAgents lists the built-in agents with their overrides. */
export async function listAgents(signal?: AbortSignal): Promise<Agent[]> {
  const body = await request<Agents>("/api/agents", { signal });
  return body.agents;
}

/** putAgent replaces an agent's class and prompt overrides; null uses the built-in. */
export function putAgent(name: string, override: AgentOverride): Promise<Agent> {
  return request<Agent>(`/api/agents/${encodeURIComponent(name)}`, {
    method: "PUT",
    body: override,
  });
}

/** resetAgent removes both overrides, so the agent runs as built. */
export function resetAgent(name: string): Promise<void> {
  return requestEmpty(`/api/agents/${encodeURIComponent(name)}`, { method: "DELETE" });
}

/** getInstructions reads the user's global About me and rules. */
export function getInstructions(signal?: AbortSignal): Promise<GlobalInstructions> {
  return request<GlobalInstructions>("/api/instructions", { signal });
}

/** putInstructions replaces both global instruction texts. */
export function putInstructions(input: GlobalInstructions): Promise<GlobalInstructions> {
  return request<GlobalInstructions>("/api/instructions", { method: "PUT", body: input });
}

/** getSettings reads the settings table and the defaults of the harness's own keys. */
export function getSettings(signal?: AbortSignal): Promise<SettingsState> {
  return request<SettingsState>("/api/settings", { signal });
}

/** putSettings writes the named keys and leaves the rest alone. */
export function putSettings(values: Settings): Promise<SettingsState> {
  return request<SettingsState>("/api/settings", { method: "PUT", body: values });
}

/** getSearchStatus reports every search backend's health, the stored keys, and the caches. */
export function getSearchStatus(signal?: AbortSignal): Promise<SearchStatus> {
  return request<SearchStatus>("/api/search/status", { signal });
}

/** putSearchKey stores a search API key, or removes it when key is empty. */
export async function putSearchKey(name: string, key: string): Promise<SearchKey[]> {
  const body = await request<{ keys: SearchKey[] }>(
    `/api/search/keys/${encodeURIComponent(name)}`,
    {
      method: "PUT",
      body: { key },
    },
  );
  return body.keys;
}

/** runSearch runs one search as web_search would, spending quota like any other. */
export function runSearch(input: SearchRequest): Promise<SearchOutcome> {
  return request<SearchOutcome>("/api/search", { method: "POST", body: input });
}

/** getSystem reports whether Docker and the sandbox image are ready. */
export function getSystem(signal?: AbortSignal): Promise<SystemStatus> {
  return request<SystemStatus>("/api/system", { signal });
}

/** listProviders lists the model providers and the kinds a new one may have. */
export function listProviders(signal?: AbortSignal): Promise<Providers> {
  return request<Providers>("/api/providers", { signal });
}

/** createProvider records a provider; its key is sealed by the harness. */
export function createProvider(input: CreateProvider): Promise<Provider> {
  return request<Provider>("/api/providers", { method: "POST", body: input });
}

/** updateProvider changes a provider's name, endpoint, or key. */
export function updateProvider(id: string, input: UpdateProvider): Promise<Provider> {
  return request<Provider>(`/api/providers/${encodeURIComponent(id)}`, {
    method: "PATCH",
    body: input,
  });
}

/** deleteProvider removes a provider with its models. */
export function deleteProvider(id: string): Promise<void> {
  return requestEmpty(`/api/providers/${encodeURIComponent(id)}`, { method: "DELETE" });
}

/**
 * probeProvider asks an endpoint which models it serves and what kind of
 * server it is. Probing a stored provider's own endpoint records the findings
 * on it.
 */
export function probeProvider(input: ProbeProvider): Promise<ProbeResponse> {
  return request<ProbeResponse>("/api/providers/probe", { method: "POST", body: input });
}

/** getModels lists the models and the one a run uses by default. */
export function getModels(signal?: AbortSignal): Promise<Models> {
  return request<Models>("/api/models", { signal });
}

/** createModel adds a model to a provider. */
export function createModel(input: CreateModel): Promise<Model> {
  return request<Model>("/api/models", { method: "POST", body: input });
}

/** updateModel changes a model. */
export function updateModel(id: string, input: UpdateModel): Promise<Model> {
  return request<Model>(`/api/models/${encodeURIComponent(id)}`, { method: "PATCH", body: input });
}

/** deleteModel removes a model. */
export function deleteModel(id: string): Promise<void> {
  return requestEmpty(`/api/models/${encodeURIComponent(id)}`, { method: "DELETE" });
}

/** testModel sends one small request to a model and reports its answer. */
export function testModel(input: TestModel): Promise<TestModelResult> {
  return request<TestModelResult>("/api/models/test", { method: "POST", body: input });
}

/**
 * getAuthStatus says whether the harness has been set up. It needs no token,
 * so it passes the connection explicitly: a stored token the harness refuses
 * must not be forgotten by a route that never needed it.
 */
export function getAuthStatus(connection: Connection, signal?: AbortSignal): Promise<AuthStatus> {
  return request<AuthStatus>("/api/auth/status", {
    connection: { ...connection, token: "" },
    signal,
  });
}

/** setupPassword chooses the sign-in password of a new harness and signs in. */
export function setupPassword(baseUrl: string, password: string): Promise<SignIn> {
  return request<SignIn>("/api/auth/setup", {
    method: "POST",
    body: { password },
    connection: { baseUrl, token: "" },
  });
}

/** signIn exchanges the password for a session token. */
export function signIn(baseUrl: string, password: string): Promise<SignIn> {
  return request<SignIn>("/api/auth/login", {
    method: "POST",
    body: { password },
    connection: { baseUrl, token: "" },
  });
}

/** signOut ends the session this browser holds. */
export function signOut(): Promise<void> {
  return requestEmpty("/api/auth/logout", { method: "POST" });
}

/** changePassword replaces the password, ending every session, and signs in again. */
export function changePassword(currentPassword: string, newPassword: string): Promise<SignIn> {
  return request<SignIn>("/api/auth/password", {
    method: "PUT",
    body: { current_password: currentPassword, new_password: newPassword },
  });
}

/** listMCPServers lists the configured MCP servers by name, with the state each is in. */
export async function listMCPServers(signal?: AbortSignal): Promise<MCPServer[]> {
  const body = await request<{ servers: MCPServer[] | null }>("/api/mcp/servers", { signal });
  return body.servers ?? [];
}

/** createMCPServer configures an MCP server; an enabled http one starts connecting. */
export function createMCPServer(input: CreateMCPServer): Promise<MCPServer> {
  return request<MCPServer>("/api/mcp/servers", { method: "POST", body: input });
}

/** getMCPServer reads everything the harness knows of one MCP server. */
export function getMCPServer(id: string, signal?: AbortSignal): Promise<MCPServerDetails> {
  return request<MCPServerDetails>(`/api/mcp/servers/${encodeURIComponent(id)}`, { signal });
}

/** updateMCPServer changes an MCP server; its connections end and start again. */
export function updateMCPServer(id: string, input: UpdateMCPServer): Promise<MCPServer> {
  return request<MCPServer>(`/api/mcp/servers/${encodeURIComponent(id)}`, {
    method: "PATCH",
    body: input,
  });
}

/** updatePluginTool changes how Sentry decides one of a server's tools. */
export function updatePluginTool(
  id: string,
  tool: string,
  input: UpdatePluginTool,
): Promise<PluginToolSettingState> {
  return request<PluginToolSettingState>(
    `/api/mcp/servers/${encodeURIComponent(id)}/tools/${encodeURIComponent(tool)}`,
    { method: "PATCH", body: input },
  );
}

/** deleteMCPServer removes an MCP server with its credentials and connections. */
export function deleteMCPServer(id: string): Promise<void> {
  return requestEmpty(`/api/mcp/servers/${encodeURIComponent(id)}`, { method: "DELETE" });
}

/**
 * connectMCPServer drops a server's connection and connects again, and
 * answers with how that went.
 */
export function connectMCPServer(id: string): Promise<MCPServerDetails> {
  return request<MCPServerDetails>(`/api/mcp/servers/${encodeURIComponent(id)}/connect`, {
    method: "POST",
    body: {},
  });
}

/** authorizeMCPServer starts an OAuth authorization and answers with where to send the browser. */
export async function authorizeMCPServer(id: string, redirectUri: string): Promise<string> {
  const body = await request<{ authorization_url: string }>(
    `/api/mcp/servers/${encodeURIComponent(id)}/authorize`,
    { method: "POST", body: { redirect_uri: redirectUri } },
  );
  return body.authorization_url;
}

/** finishMCPAuthorization hands the authorization server's answer to the harness. */
export async function finishMCPAuthorization(input: OAuthCallback): Promise<string> {
  const body = await request<{ server_id: string }>("/api/mcp/oauth/callback", {
    method: "POST",
    body: input,
  });
  return body.server_id;
}

/** signOutMCPServer revokes and forgets a server's tokens. */
export function signOutMCPServer(id: string): Promise<void> {
  return requestEmpty(`/api/mcp/servers/${encodeURIComponent(id)}/authorization`, {
    method: "DELETE",
  });
}

/** readMCPResource reads one resource of a server. */
export async function readMCPResource(id: string, uri: string): Promise<ContentDetail[]> {
  const body = await request<{ contents: ContentDetail[] | null }>(
    `/api/mcp/servers/${encodeURIComponent(id)}/resources/read`,
    {
      method: "POST",
      body: { uri },
    },
  );
  return body.contents ?? [];
}

/** getMCPPrompt renders one prompt of a server with its arguments. */
export function getMCPPrompt(
  id: string,
  name: string,
  args: Record<string, string>,
): Promise<MCPPromptResult> {
  return request<MCPPromptResult>(`/api/mcp/servers/${encodeURIComponent(id)}/prompts/get`, {
    method: "POST",
    body: { name, arguments: args },
  });
}

/** answerElicitation delivers the user's answer to an MCP tool call waiting on it. */
export function answerElicitation(id: string, answer: ElicitationAnswer): Promise<void> {
  return requestEmpty(`/api/elicitations/${encodeURIComponent(id)}/answer`, {
    method: "POST",
    body: answer,
  });
}

/** testNotification queues a test to the configured ntfy topic. */
export function testNotification(): Promise<void> {
  return requestEmpty("/api/notifications/test", { method: "POST" });
}

/** getWithheld reads a page of removals, newest first; `before` is the previous page's cursor. */
export function getWithheld(before?: string, signal?: AbortSignal): Promise<WithheldPage> {
  return request<WithheldPage>("/api/withheld", { query: { before }, signal });
}

/** listMemories lists or, with q, searches memories; a list is paged by `after`. */
export function listMemories(
  query: MemoryListQuery = {},
  signal?: AbortSignal,
): Promise<MemoryPage> {
  const text = (v: string | number | boolean | undefined) =>
    v === undefined ? undefined : String(v);
  return request<MemoryPage>("/api/memories", {
    query: {
      q: query.q,
      type: query.type,
      state: query.state,
      pinned: text(query.pinned),
      include_archived: text(query.include_archived),
      limit: text(query.limit),
      after: query.after,
    },
    signal,
  });
}

/** getMemory reads one memory in full, with the content_sha later changes need. */
export function getMemory(name: string, signal?: AbortSignal): Promise<Memory> {
  return request<Memory>(`/api/memories/${encodeURIComponent(name)}`, { signal });
}

/** editMemory changes a memory; a stale content_sha is a 409 and a flagged edit comes back pending. */
export function editMemory(name: string, input: EditMemoryRequest): Promise<Memory> {
  return request<Memory>(`/api/memories/${encodeURIComponent(name)}`, {
    method: "PATCH",
    body: input,
  });
}

/** setMemoryPinned pins or unpins a memory; a pin is refused over 12 pins or 3,000 tokens. */
export function setMemoryPinned(
  name: string,
  pinned: boolean,
  contentSha?: string,
): Promise<Memory> {
  return request<Memory>(`/api/memories/${encodeURIComponent(name)}/${pinned ? "pin" : "unpin"}`, {
    method: "POST",
    body: { content_sha: contentSha },
  });
}

/** archiveMemory moves a memory to archived; the reason defaults on the server. */
export function archiveMemory(name: string, reason?: string, contentSha?: string): Promise<Memory> {
  return request<Memory>(`/api/memories/${encodeURIComponent(name)}/archive`, {
    method: "POST",
    body: { reason, content_sha: contentSha },
  });
}

/** purgeMemory removes a memory's file and row; git history, sessions and backups may still hold it. */
export function purgeMemory(name: string, contentSha?: string): Promise<void> {
  return requestEmpty(`/api/memories/${encodeURIComponent(name)}`, {
    method: "DELETE",
    query: { content_sha: contentSha },
  });
}

/** getInboxCount reads how many memories wait for an answer, for the badge. */
export function getInboxCount(signal?: AbortSignal): Promise<InboxCount> {
  return request<InboxCount>("/api/inbox/count", { signal });
}

/** listInboxMemories lists pending memories in full, with their screen verdict; paged by `after`. */
export function listInboxMemories(
  query: InboxListQuery = {},
  signal?: AbortSignal,
): Promise<InboxPage> {
  return request<InboxPage>("/api/inbox/memories", {
    query: {
      limit: query.limit === undefined ? undefined : String(query.limit),
      after: query.after,
    },
    signal,
  });
}

/**
 * acceptMemory makes a pending memory active, with any edit given. content_sha
 * is required; a repeated or stale answer is a 409 and a credential is a 400.
 */
export function acceptMemory(name: string, input: EditMemoryRequest): Promise<Memory> {
  return request<Memory>(`/api/inbox/memories/${encodeURIComponent(name)}/accept`, {
    method: "POST",
    body: input,
  });
}

/** rejectMemory archives a pending memory; content_sha is required. */
export function rejectMemory(name: string, input: RejectMemoryRequest): Promise<Memory> {
  return request<Memory>(`/api/inbox/memories/${encodeURIComponent(name)}/reject`, {
    method: "POST",
    body: input,
  });
}

/** listInboxTripwires lists the tripwire entries nobody has answered, newest first. */
export function listInboxTripwires(signal?: AbortSignal): Promise<TripwireEntries> {
  return request<TripwireEntries>("/api/inbox/tripwires", { signal });
}

/** listPluginChanges lists the plugin tools whose description or schema changed, newest first. */
export function listPluginChanges(signal?: AbortSignal): Promise<PluginChanges> {
  return request<PluginChanges>("/api/inbox/plugins", { signal });
}

/** seePluginChange marks a change seen: the tool's text as changed becomes what later changes compare with. */
export function seePluginChange(id: string): Promise<void> {
  return requestEmpty(`/api/inbox/plugins/${encodeURIComponent(id)}/seen`, { method: "POST" });
}

/** getTripwireCounts reads how often each tripwire fired and was answered "this was fine". */
export function getTripwireCounts(signal?: AbortSignal): Promise<TripwireCounts> {
  return request<TripwireCounts>("/api/tripwires/counts", { signal });
}

/** answerTripwire answers an entry: "fine" ends the hold, "stop" aborts the run (or just closes the entry when it ended). 409: answered already. */
export function answerTripwire(id: string, answer: "fine" | "stop"): Promise<TripwireEntry> {
  return request<TripwireEntry>(`/api/inbox/tripwires/${encodeURIComponent(id)}/${answer}`, {
    method: "POST",
  });
}

/** listSkills lists every installed skill, by name. */
export function listSkills(signal?: AbortSignal): Promise<SkillList> {
  return request<SkillList>("/api/skills", { signal });
}

/** getSkill reads one skill in full: body, file list and screen result. */
export function getSkill(name: string, signal?: AbortSignal): Promise<Skill> {
  return request<Skill>(`/api/skills/${encodeURIComponent(name)}`, { signal });
}

/**
 * installSkill uploads a zip. The skill arrives disabled with its warnings and
 * screen hits; a zip over 5 MiB is a 413 and a credential in it a 400.
 */
export function installSkill(file: Blob): Promise<SkillInstall> {
  const form = new FormData();
  form.append("file", file, file instanceof File ? file.name : "skill.zip");
  return request<SkillInstall>("/api/skills", { method: "POST", form });
}

/** setSkillEnabled enables or disables a skill; enabling past the catalog budget is a 409, with no exact count a 503. */
export function setSkillEnabled(name: string, enabled: boolean): Promise<Skill> {
  return request<Skill>(
    `/api/skills/${encodeURIComponent(name)}/${enabled ? "enable" : "disable"}`,
    { method: "POST" },
  );
}

/** deleteSkill removes a skill's directory and row. */
export function deleteSkill(name: string): Promise<void> {
  return requestEmpty(`/api/skills/${encodeURIComponent(name)}`, { method: "DELETE" });
}

/** getHalt reads whether Eika is halted. */
export function getHalt(signal?: AbortSignal): Promise<Halt> {
  return request<Halt>("/api/halt", { signal });
}

/** halt stops every run and every tool call until resume; halting twice changes nothing. */
export function halt(input: HaltRequest = {}): Promise<Halt> {
  return request<Halt>("/api/halt", { method: "POST", body: input });
}

/** resumeHalt lifts the halt; the runs it aborted stay aborted. */
export function resumeHalt(): Promise<Halt> {
  return request<Halt>("/api/halt/resume", { method: "POST" });
}

/** Guard and trusted web sources. */
export function getGuard(signal?: AbortSignal) {
  return request<GuardHealth>("/api/guard", { signal });
}
export function getBlockedHosts(signal?: AbortSignal) {
  return request<{ hosts: string[] }>("/api/blocked-hosts", { signal });
}
export function addBlockedHost(host: string) {
  return requestEmpty("/api/blocked-hosts", { method: "POST", body: { host } });
}
export function removeBlockedHost(host: string) {
  return requestEmpty(`/api/blocked-hosts/${encodeURIComponent(host)}`, { method: "DELETE" });
}
export function getTrustedSources(signal?: AbortSignal) {
  return request<{ hosts: string[] }>("/api/trusted-sources", { signal });
}
export function addTrustedSource(host: string) {
  return requestEmpty("/api/trusted-sources", { method: "POST", body: { host } });
}
export function removeTrustedSource(host: string) {
  return requestEmpty(`/api/trusted-sources/${encodeURIComponent(host)}`, { method: "DELETE" });
}
export function trustWithheld(id: string) {
  return requestEmpty(`/api/withheld/${encodeURIComponent(id)}/trust`, { method: "POST" });
}
