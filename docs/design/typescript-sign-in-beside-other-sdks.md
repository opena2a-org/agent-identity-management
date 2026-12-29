# A sign-in of its own for the TypeScript SDK, beside the Python and Java SDKs: Design Note

**Status:** Draft for the maintainers' decision. This note changes no code. Section 1 says what exists today. Every other section is a proposal, and nothing in it is built.
**Date:** 2026-12-29
**Audience:** the maintainers of the TypeScript SDK and of the server, and whoever builds a row of the table in section 6.

---

## The problem

A TypeScript program should get a working sign-in on a machine where Python or Java SDK processes may run at the same time. The server's rule stays as it is: a refresh token it has retired, when presented again, is refused and its token family ends (F1). The server retires a token only when it is about to answer with a pair (F3, F4). So one thing must never happen: **a refresh token that the server has retired, or may have retired, is presented again.** The rule of section 4 keeps this for every retirement the server makes in answer to a TypeScript process. Section 5 names the one case that no SDK can see.

An earlier draft tried one exclusion that all three languages take around the one stored refresh token. Readers found five kinds of hole in it: a short server outage that removed a good sign-in, a loader that stood still and wrote a retired token back, a copy or a legacy file that was adopted again, a read of the key store that rewrote the record, and a delete that could remove another program's file. Each mend opened the next. All five come from the same cause: one token that is accepted once, shared by three runtimes that have no lock in common (F16, F17, F24) and several copies of the file (F19, F22).

This note asks the question again, wider, among three options, and decides for the simplest safe one. A server that accepts a refresh token twice for a short time is not an option: it would weaken the rule of F1.

Three words are used with one meaning each:

- A token is **presented** when it is sent to the server's refresh route.
- A **pair** is an access token and a refresh token that the server answered together.
- A **holder** is the one process that may present a token at that moment.

Sections 2 to 4 hold the decision and its rule. Sections 1 and 8 are the evidence for them.

## 1. The facts that decide

Each statement about today's code has a number, F1 to F43. Section 8 lists each with its file and lines. Nothing but one check of the Node standard library was run for this note (F34).

### 1.1 How each language reads, refreshes and stores the sign-in today

| | Python | Java | TypeScript |
| --- | --- | --- | --- |
| signs in | by the device sign-in, from `aim-sdk login` and from `secure()` (F13, F14) | not at all: it has no sign-in and no sign-out request (F26) | not at all: its reader names the Python command (F29), and no source line names a sign-in route (F31) |
| reads | the record, then a legacy file, then a download's copy, and saves what it found as the record (F19) | environment variables, then the file, then a legacy file and copies, and saves what it found as the record (F22) | the one file, read only: no folder made, no file written, no lock, nothing sent (F27) |
| refreshes | under its lock: reads the record again, uses a stored pair that is still valid, otherwise presents the stored token once (F15) | under its lock, in the same three steps (F25) | never: no source line names the refresh route (F31) |
| lock | `flock`, and on Windows a lock of one byte; a waiter gives up after 60 seconds (F16) | a record lock on the same lock file (F24) | none (F27) |
| stores | in the file, or in the system key store when one works, and then the file holds a reference and no token (F18) | in the file under the home folder (F22) | nothing (F27) |

Three things follow.

- On Linux the Python lock and the Java lock do not exclude each other. Each SDK says so in its own text (F17, F24). No lock exists today that all three languages can take: the Node standard library has no `flock` (F34).
- Where the Python SDK uses the system key store, the file holds no token (F18). The TypeScript reader then answers "not signed in" (F28), and the Java loader does not take such a file for a sign-in (F23). So the three languages share a sign-in today only where the Python SDK uses the file store.
- The Python and Java loaders take any file with a key `refreshToken` or `refresh_token` for a sign-in, in several places (F19, F20, F22, F23).

### 1.2 How a TypeScript process could get a sign-in of its own today

The server already has everything a sign-in of its own needs.

- It has a device sign-in: one route gives a code, one route is polled for the pair, and a signed-in user approves the code in the browser (F7). The client id of the request is optional (F8), so the routes do not ask which SDK calls them.
- One approval mints one pair (F9), and that pair starts a new token family (F10). So a second sign-in on the same machine is a second family, and a reuse ends the family it happened in (F3).
- Logout with a refresh token ends the family of that token (F11). So signing out of one family leaves the other signed in.
- The sign-in this gives does not last. Its pair is a login pair, which records the time of the sign-in (F40). A sign-in ends when `JWT_SESSION_MAX_AGE` has passed since that time, 8 hours by default, however often it is refreshed, and from then on the server refuses its refresh token and its access tokens (F39). The refresh route refuses with status 401, before it mints or retires anything (F41). The sign-in of `aim-sdk login` ends in this way today, and a sign-in of the TypeScript SDK would.
- The refresh route and the logout route are the ones the Python SDK calls today (F12, F15, F21). A TypeScript client calls the same two.
- The server's other sign-ins do not fit a program at a terminal: a local login with an email address and a password, and a sign-in through an organisation's identity provider, which comes back to the dashboard (F38). The token of an SDK download is a third kind, which the server rotates on every refresh (F2).
- The refresh route answers a pair with the field `rotated`, which says whether the presented token was retired (F4). Of the three outcomes of a retirement, only one is a refusal, and it is the reuse of F1 (F3). After the retirement of a sign-in's token the route has no refusal left (F4).
- The route refuses a token with status 401 and with no other status (F42). The rate limit that stands before it answers a request over its limit with status 429 (F12, F43). The Python SDK leaves a token only after a 401: after any other answer without a pair its next refresh presents the token again (F15).

The TypeScript SDK has none of the client side. Its only token request is the one an agent makes with its own key (F30). It has no device sign-in, no refresh, no logout (F31), and no `secure()` (F32). Its package declares one command, `aim-arp` (F33). One of its source files already says of its own code that it makes the folder `.aim` with mode 0700 and writes a file of mode 0600 under it (F36), so a place of its own under that folder is nothing new to it.

### 1.3 What the user does once under each option

No option has a sign-in that is made once. Every sign-in by a code ends 8 hours after it was made by default, however often it is refreshed (F39, F40), and is then made again. So each option has a part that is done once and a part that comes again.

- **(c)** Once: nothing. Each time: signs in with the TypeScript SDK, by approving a code in the browser, and a user of the Python or Java SDK also runs `aim-sdk login`. That is two approvals where one SDK needs one. Each is signed out separately.
- **(b)** Once: sets the Python SDK to the file store (F18). Each time: signs in with `aim-sdk login`. In between, a Python or Java process must refresh at least once in each life of an access token, 2 hours by default (F6), for as long as a TypeScript program runs.
- **(a)** Once: replaces every SDK on the machine by a version that knows the new rule. Each time: signs in with `aim-sdk login`.

## 2. The three options against the needs

| need | (c) a sign-in of its own for TypeScript | (b) TypeScript never presents the stored token | (a) one exclusion every language takes |
| --- | --- | --- | --- |
| No refresh token presented twice | Yes, for every token the server retired or may have retired in answer to a TypeScript process. One rename decides the holder (section 4), and across languages nothing is shared. A token the server refused or handed back is presented again, which retires nothing (section 4.2). | Yes for TypeScript, which presents nothing. | Only among SDK versions that know the rule. |
| No cross-language rule that an installed SDK version does not know | Yes. There is no cross-language rule. | Yes. | No. Every installed Python and Java version refreshes by today's rule (F15, F25) until it is replaced. |
| A crashed holder does not block others for long | Yes. At each call a waiter gives up after 20 seconds at most and sends nothing. The sign-in is then made again; no holder is ever passed over. | Nothing is held. | Only with a rule that judges a holder dead. That judgement is where the earlier draft's holes began. |
| Linux, macOS and Windows with the standard library alone | Yes: make a folder, rename a file, rename a folder, read, write, list, delete (F34). | Yes. | Yes, but only with a lock made by creating something, which the system does not let go when its holder dies (F34). |
| What the user must do | One more sign-in each time a sign-in ends, after 8 hours by default (F39), and one more sign-out. | One sign-in each time, with `aim-sdk login`. Keep a Python or Java process refreshing, with the file store. | One sign-in each time, with `aim-sdk login`. Replace every SDK on the machine first. |
| Build tasks | 7 (section 6), in one language and one server test. | 2: read the stored pair, and say what to do when there is none. | 18 in the earlier draft, across three languages. |

Option (b) alone gives no sign-in that keeps working: on a machine that runs only TypeScript no process refreshes, and with the system key store there is nothing to read (F18, F28).

## 3. The recommendation

**Option (c): the TypeScript SDK keeps a sign-in of its own, in a place of its own, and only TypeScript processes share it.** The view this note was asked to confirm or overturn is confirmed: reading the code shows that a sign-in of its own needs no new server route (F7 to F11).

The reasons:

- The five kinds of hole all need something shared across runtimes: a record, a lock, a copy, a key store. Under (c) the TypeScript SDK shares none of them, so those holes have nothing to open in. Section 4.4 goes through the five.
- The rule fits in eight steps. It asks no process id and makes no guess whether another process is alive, and a clock decides only how long a process waits or holds back. Each of the five failures of section 4.3 is settled by one step.
- No installed SDK has to change. A file is a sign-in to the Python and Java loaders only by its keys (F20, F23), and the record has none of them (section 4.1).
- When the rule does give up, the cost is one language's sign-in, which is one approval in a browser. Under (a) the same choice would cost all three languages their sign-in at once.

What is given up:

- The developer signs in for TypeScript as well, and signs out of it as well. This is not paid once: every sign-in ends 8 hours after it was made by default (F39), so a developer who uses the TypeScript SDK beside another approves two codes each time, where options (a) and (b) ask for one. That second approval is the lasting price of (c). It does not change the choice: a sign-in ends in the same way under all three options, option (b) still gives no sign-in where only TypeScript runs, and option (a) still shares one token among three runtimes. The server then holds two token families for that developer and machine (F10).
- A refresh whose end is not known costs a new TypeScript sign-in: the holder died, lost its connection, or was answered with an error from the server's side, after its token was sent. The rule does not try to recover that sign-in, because recovering it is where a second presentation would come from.
- The record is a file that only its owner can read. The TypeScript SDK does not use the system key store.
- The gap between Python and Java on Linux (F17, F24) stays as it is. This note does not close it; open question 6 asks whether each of them should get a sign-in of its own in the same way.

Option (b) is not needed as a step before (c). Option (a) is withdrawn.

## 4. The rule, for option (c)

### 4.1 The place

- **The folder.** A folder named `typescript` inside the folder `.aim` of the home folder, made with mode 0700. Nothing but the TypeScript SDK reads or writes it.
- **A sign-in folder.** One folder for one sign-in, named `sign-in-<id>`, inside the folder, mode 0700. `<id>` is the time of the sign-in in UTC followed by random characters, so no name comes twice and the newest sorts last.
- **The record.** The file `record.json` in the sign-in folder, mode 0600. It holds the server address, the refresh token, the access token and the time the access token ends. The two tokens stand under keys of the TypeScript SDK's own, `signInRefreshToken` and `signInAccessToken`. It holds none of the keys by which the Python and Java loaders take a file for a sign-in (F20, F23), so a copy of it under any name is not a sign-in to them.
- **A taken file.** The record under the name `taken-<t>-<r>.json`, while one process presents its token. `<t>` is the time it was taken and `<r>` is random.

So the path of the record is, from the home folder: `.aim`, then `typescript`, then `sign-in-<id>`, then `record.json`. Step 8 says how a sign-out removes it.

**Signing in** is the device sign-in of F7. When the pair has arrived, the command writes the record into a new folder under a name that no reader looks for, and renames that folder to `sign-in-<id>`. A sign-in folder so appears whole or not at all. Then the command signs out of every older sign-in folder by step 8.

### 4.2 The steps

Three sentences hold at every step.

- A refresh token is in one place: the record, or one taken file. It gets from one to the other by a rename. Nothing copies it.
- Only the process whose rename made a taken file reads it, and it presents the token it read there once.
- A taken file becomes the record again only when its token was not presented, or when the request was refused.

A process that needs an access token does this:

1. **Find.** List the folder. The sign-in folder is the one named `sign-in-<id>` that sorts last. With none, say "not signed in" with the sign-in command, and send nothing.
2. **Use what is fresh.** Read the record. When its access token has more than 60 seconds left, use it and stop. Reading takes nothing and writes nothing. With no record in the sign-in folder, go to step 7.
3. **Take.** Rename `record.json` to `taken-<t>-<r>.json`. The file system gives a rename of one name to one process. A process whose rename fails is not the holder: go to step 7.
4. **Read what was taken.** Read the taken file, and from here on use only what it holds, never what step 2 read. When it cannot be read, send nothing and start again at step 1. When its access token is fresh, another process refreshed in between: give the file back by step 6b and use that token.
5. **Ask first, then present once.** Make the checks of the address that the Python SDK makes before a request (F35). Then send the server one request that carries no token, with a limit of 5 seconds, as `aim-sdk login` does before it starts a sign-in (F37). When no answer comes, or the answer has a status of 500 or more, the token was not presented: go to step 6b. Otherwise send one request to the refresh route with the taken refresh token, with a limit of 10 seconds for the answer.
6. **Settle by the answer.**
   - **6a. A pair.** Write a new record, with the tokens of the answer, to a file of another name in the sign-in folder, flush it, and rename it to `record.json`. Then delete the taken file; one that is left beside a record is read by nobody. When the write or the rename fails, keep the pair in memory, use its access token, and leave the taken file where it is. The holder may try this store again, and stores nothing else.
   - **6b. A refusal, or no token presented.** A refusal is an answer with a status from 300 to 499: the request was turned down or sent elsewhere, by the route before a retirement or in the place of one (F3, F4), by the rate limit that stands before the route (F12, F43), or by whatever stands in front of the server. A redirect is not followed. Rename the taken file back to `record.json`. What the process does next depends on what was answered.
     - **Status 401.** This is how the route refuses a token, at the end of a sign-in as well (F41, F42). Say that the server refused the sign-in and name the sign-in command. This process does not take that token again, as a Python process does not after a 401 today (F15).
     - **Any other status of the range**, the 429 of the rate limit among them (F43). The request was turned down, and nothing was said against the token. Say that the server did not take the request now, with its status and its words, and that the sign-in is kept; name no sign-in command. For one minute, the time the rate limit counts by (F43), this process does not take the token: a call that comes to step 3 in that minute says the same and sends nothing. After it the process takes the token again when it needs one.
     - **No token presented in step 5.** Say that the server cannot be reached now and that the sign-in is kept.
   - **6c. Anything else after the token was sent.** That is no answer within the limit, a connection that was cut, an answer that cannot be read as a pair, or an answer with a status of 500 or more, which can come from something in front of the server after the server did its work. Leave the taken file where it is. Say that the sign-in must be made again, and name the command. Nobody presents that token again.
7. **Wait.** A process that is not the holder reads the sign-in folder every 100 milliseconds, for 20 seconds at most, which is longer than the two limits of step 5 together. When a record is there, go to step 2, and to step 3 once more at most. When none came, say that another process was renewing the sign-in and did not finish, name the sign-in command, and send nothing. A waiter looks for the record and for nothing else. It opens no taken file and judges by no taken file's name or time, so one that step 6a left behind changes nothing for it. The time in a taken file's name is there for a person who looks into the folder; no step reads it.
8. **Sign out.** Rename the sign-in folder to a name that no step reads. From that moment no process finds the sign-in and no holder can store into it. Then post the server's logout with the refresh token found inside, which ends the family (F11), and delete the renamed folder. When the folder cannot be renamed, say that the machine is not signed out and end with exit code 1.

Time decides only how long a waiter waits and how long a process that was turned down holds back. It never decides who may present.

Step 6b is why a refusal removes nothing. The route refuses in the same words when its own store is not answering (F5), and a rule that dropped the token then would be the first of the five holes again. So a token refused with status 401 stays in the record, and each process presents it once more at most. When the refusal was a lasting one, those presentations are refused as well. An answer with another status of the range was no judgement on the token, so no process leaves the token for it: a rate limit that is over, or a fault in front of the server that is mended, gives every process its sign-in back with nothing done by the developer.

Step 6c is the other side. Where the end of an exchange is not known, the server may have retired the token, so it is not presented again, and the cost is a new sign-in. Step 5 asks first so that a server that is down does not put a process there.

A stricter rule, the same token never twice whatever the answer, cannot hold on a server that hands the presented token back (F2, F4).

### 4.3 Five failures, walked

| failure | what the steps do | a retired token presented again? | what it costs |
| --- | --- | --- | --- |
| Two processes at once | Both reach step 3. One rename succeeds. The other process waits by step 7 and reads the new record. | No. One process holds the token. | Nothing. |
| A write that fails | Step 6a: the new pair stays in the holder's memory. The taken file is not renamed back after an answer with a pair, so the retired token never returns to the record. Other processes give up by step 7. | No. | A new sign-in. |
| A holder that stalls before its request | The token is in its taken file, which no other process reads. Others give up after 20 seconds and send nothing. When the holder goes on, it presents once and settles by step 6. | No. | Others see one error until the holder has stored. |
| A holder that stalls after the answer | The same as the row above: the record is absent until the holder stores by step 6a. When it never does, the taken file stays and step 7 names the sign-in command. | No. | An error until the holder stores, or a new sign-in. |
| Logout during a refresh | Step 8 renames the sign-in folder. The holder's rename of step 6a or 6b then fails, because the folder of that name is gone, and it stores nothing. The logout ends the family on the server (F11). | No. | Nothing: the machine is signed out, as asked. |

### 4.4 The five earlier kinds of hole

| the hole | why it has nothing to open in |
| --- | --- |
| A short server outage removes a good sign-in | A refusal gives the record back unchanged (step 6b). A server that is down or cannot be reached is asked first and is sent no token (step 5). Only an exchange whose end is not known leaves the token taken (step 6c), because the server may have retired it (F3). |
| A process that stood still writes a retired token back | The record is written in two ways only: a new record after an answer with a pair, and a taken file renamed back when its token was not presented or was refused. A token held in memory is never written and never presented (step 4). |
| A copy or a legacy file is adopted again | The TypeScript SDK reads its sign-in in one place and adopts no file. The record is not a sign-in to the other loaders (section 4.1). |
| A read of the key store rewrites the record | No key store and no lock of today is used. |
| A delete removes another program's file | Sign-out renames one folder inside the TypeScript SDK's own folder and deletes only the folder it renamed. |

## 5. What stays possible, and the sentence for the READMEs

In plain words:

- Every sign-in ends. It lasts 8 hours by default, however often it is refreshed, and the time is the server's setting (F39). The rule does not count it. It learns the end from the server: the refresh is refused with status 401 (F41), and step 6b names the sign-in command. The server also refuses an access token of that sign-in (F39), which step 2 can still take for fresh until that token's own end; open question 10 asks what `secure()` says then. A TypeScript program that runs longer than a sign-in lasts needs a person to approve a code again. None of the three options changes this.
- A refresh whose end is not known ends the TypeScript sign-in on that machine: it was cut off after the token was sent, or it was answered with an error from the server's side. The developer signs in again. This is the price of never presenting such a token again and of never passing over a holder.
- A token the server refused with status 401 stays in the record, and each process presents it once more at most (step 6b). No SDK can tell a lasting refusal from one that passes (F5). After a lasting one, each of those presentations is refused again. After one that passes, a process that was refused has left a good token, as a Python process does today (F15). It has the sign-in again when another process has stored a new pair, or when it is started again.
- While the server turns requests down with another status, such as the 429 of its rate limit (F43), each process presents the token once a minute at most and says that the sign-in is kept (step 6b).
- A slow holder looks like a dead one to a waiter. A waiter can report an error although the holder stores a moment later. The next call works. After a holder that died, each call of another process waits its 20 seconds before it names the sign-in command, until the sign-in is made again: no waiter judges a holder by its taken file, so none can give up sooner.
- A copy of the sign-in folder made outside the SDK, such as one restored from a backup or built into an image, is a second holder of one token. The server's rule then ends that family (F1). This is the case no SDK can see, so each machine signs in for itself.
- The rule leans on the file system giving one rename to one process. Open question 3 asks about home folders on a network file system.
- A sign-out that does not reach the server removes the sign-in from the machine and leaves the family alive on the server. The command says so, as `aim-sdk logout` does today (F21). On a server without Redis a logout cannot revoke a sign-in at all (F2).
- Whoever can read the home folder as the developer can read the record, as with the file store of today (F18).
- The Python and Java SDKs are as they were, with the gap of F17 and F24 on Linux.

The sentence for the READMEs:

> The TypeScript SDK keeps its own sign-in on this machine. Sign in with the TypeScript SDK even when `aim-sdk login` was already run for the Python or Java SDK, and sign out of each separately. Like the sign-in of `aim-sdk login`, it ends 8 hours after it was made unless the server sets another time, however often it is refreshed, and the SDK then asks you to sign in again. It asks the same when a refresh is cut off; it does not present a refresh token again once the server may have replaced it.

## 6. Build order

One row is one pull request. A file marked NEW does not exist yet. Rows T1 and B1 need no other row.

| row | what | needs | files | the test that fails before and passes after |
| --- | --- | --- | --- | --- |
| T1 | The place and its reader: steps 1 and 2, the modes, the answer "not signed in". No request. | | sdk/typescript/src/auth/own-sign-in.ts (NEW) and its test (NEW) | A record under a temporary home is found and read. The folder and the record are made with modes 0700 and 0600. The record holds none of the keys of F20 and F23. |
| T2 | Take, give back and store: steps 3, 4 and 6, with no request. | T1 | the file of T1, and a test that starts processes (NEW) | Twenty processes started together try to take one record, and exactly one has a taken file. A store into a sign-in folder that was renamed away fails and leaves no file. |
| T3 | The one presentation and the wait: steps 5 and 7, against a server the test starts. | T2 | sdk/typescript/src/auth/own-sign-in-refresh.ts (NEW) and its test (NEW) | The test server counts each token. After a pair, after an answer of status 500 to the token and after a cut connection, it never sees that token again. After a refusal, and when the first request got no good answer, the record is unchanged. After an answer of status 401 the same process sends that token no more. After one of status 429 it names no sign-in command and sends the token again, a minute later and not before. A waiter returns within 21 seconds and sends nothing. With an old taken file left beside the record, the waiter of a later refresh still waits, and reads the new record. |
| T4 | The sign-in by the device routes and the sign-out of step 8, as commands. | T1 | sdk/typescript/src/cli/sign-in.ts (NEW), `sdk/typescript/package.json` | The sign-in leaves one sign-in folder with one record. A sign-out while a refresh is held leaves no sign-in folder, and the refresh stores nothing. |
| T5 | `secure()` in TypeScript takes its access token by steps 1 to 7. | T3, T4, and the task that gives the TypeScript SDK a `secure()` (F32) | named by that task | A program that calls it twice at once on a machine with one record makes one refresh request. |
| B1 | A server test that holds the order the rule leans on (F3, F4): a token the route refused while its store did not answer (F5) is accepted when it is presented again. The server's code does not change. | | `apps/backend/internal/interfaces/http/handlers/auth_refresh_handler_test.go` | The test is new and passes on today's code. It is there to fail on a later change that retires a token and then refuses. |
| D1 | The READMEs carry the sentence of section 5, and the reader of the shared file stays a reader. | T4 | `sdk/typescript/README.md`, `sdk/python/README.md`, README.md | A docs test fails while the TypeScript README lacks the sentence, its words on the end of a sign-in among them, and while a TypeScript source line presents the refresh token of the shared file. |

## 7. Open questions

| no. | the question | who can answer it |
| --- | --- | --- |
| 1 | What is the TypeScript sign-in command called, and does `secure()` start the device sign-in itself when no record is found, as the Python `secure()` does (F14)? | The maintainers of the TypeScript SDK, with whoever builds its `secure()`. |
| 2 | Is every refusal of the refresh route, an answer with a status from 300 to 499, given before the retirement or in its place? As read, yes (F3, F4, F42). Row B1 holds it with a test. | The maintainers of the server. |
| 3 | Does every file system a home folder stands on give one rename to one process, a network file system among them? Where one does not, should the SDK refuse to store a sign-in there? | The maintainers of the TypeScript SDK, with a test on each of the three systems. |
| 4 | On Windows, can a folder be renamed while another process has a file in it open, and what stands in the place of the modes 0700 and 0600? | The maintainers of the TypeScript SDK, with a test on Windows. |
| 5 | When step 8 finds only a taken file whose token the server has already retired, does a logout with that token still end the family? The lines of F11 do not settle this case. | The maintainers of the server. |
| 6 | Should the Python and the Java SDK each get a sign-in of their own in the same way, which would close the gap of F17 and F24? | The project lead, with the maintainers of the two SDKs. |
| 7 | Should the device sign-in of the TypeScript SDK send a client id of its own (F8)? | The maintainers of the server and of the TypeScript SDK. |
| 8 | Are 5, 10 and 20 seconds the right limits for the first request, the answer and the wait? | The maintainers of the TypeScript SDK. |
| 9 | Which of the requests the server answers today should step 5 ask first with, so that a good answer shows that the refresh route can be reached? `aim-sdk login` asks the server address itself (F37). | The maintainers of the server. |
| 10 | After the end of a sign-in the server refuses an access token that step 2 still takes for fresh (F39). What does `secure()` say when a request is refused in that way, and for which requests does a running program need the sign-in at all once its agent is registered? | The maintainers of the TypeScript SDK, with whoever builds its `secure()`. |

## 8. Where each statement was read

Every statement of this page about what the code does today is one of F1 to F43. Each was read at commit `9b3a64fbd16fc1647ff1fd1e0964a325612f79ff`, at the file and the lines below. F26, F31 and F32 rest on searches, and F34 on one command that was run; they are described under the table.

| no. | the statement, in short | file | lines |
| --- | --- | --- | --- |
| F1 | A refresh that rotates retires the token it was given. A retired token presented again is refused, and its token family ends. | `docs/security/token-rotation.md` | 34-40 |
| F2 | Not every refresh rotates. A sign-in from `aim-sdk login` is rotated only by a server with Redis; without it the server answers with the refresh token it was given, and logout cannot revoke it. | `docs/security/token-rotation.md` | 14-18 |
| F3 | The refresh route works in this order: validate, mint, retire, answer. A response lost after the retirement costs a new sign-in. A retirement has three outcomes for a sign-in's token: it lost to another presentation, which is a reuse and is refused; it retired the token; or it did not, and the presented token goes back unchanged. | `apps/backend/internal/interfaces/http/handlers/auth_refresh_handler.go` | 473-507 |
| F4 | After the retirement the route refuses only a token of an SDK download; for a sign-in's token a later failure is logged and does not change the answer. The answer is the pair with a field `rotated`: true only when the presented token was retired and a new one issued. | `apps/backend/internal/interfaces/http/handlers/auth_refresh_handler.go` | 509-570, 574-580, 593-595 |
| F5 | A token the revocation store calls revoked is refused. When the store did not answer, the token can be refused in the same words, and nothing is recorded. | `apps/backend/internal/interfaces/http/handlers/auth_refresh_handler.go` | 343-355 |
| F6 | An access token lasts 2 hours by default, and the SDK refreshes it within a minute of its end. | `docs/security/token-rotation.md` | 365-366 |
| F7 | The server has a device sign-in: a route that gives a code, a route polled for the pair, and an approval that needs a signed-in user. | `apps/backend/cmd/server/main.go` | 2060-2070 |
| F8 | The client id of a device code request is optional; the server fills one in when none is given. | `apps/backend/internal/interfaces/http/handlers/device_auth_handler.go` and `apps/backend/internal/application/device_auth_service.go` | 33-47 and 104-106 |
| F9 | One approval mints one pair. | `apps/backend/internal/application/device_auth_service.go` | 199-205 |
| F10 | The refresh token of a sign-in's pair starts a new token family. | `apps/backend/internal/infrastructure/auth/jwt.go` | 505-510 |
| F11 | Logout with a refresh token revokes that token and the whole family it belongs to. | `apps/backend/internal/interfaces/http/handlers/auth_handler.go` and `apps/backend/internal/infrastructure/auth/jwt.go` | 336-337 and 298-324 |
| F12 | The refresh route and the logout route stand in one group behind the strict rate limit. | `apps/backend/cmd/server/main.go` | 2073-2077 |
| F13 | `aim-sdk login` signs in by the device sign-in and stores the server address, the refresh token and the access token. | `sdk/python/aim_sdk/cli.py` | 844, 883, 901-911 |
| F14 | The Python `secure()` signs the machine in by the same device sign-in. | `sdk/python/aim_sdk/cli.py` | 944-948, 1038-1062 |
| F15 | The Python refresh runs under its lock: it reads the record again, uses a stored pair with more than 60 seconds left, and otherwise presents the stored token with one request that has a limit of 10 seconds. A token the server answered with status 401 is not presented again by that process. After any other answer without a pair nothing is kept of the refusal, so the next refresh of the process presents the token again. | `sdk/python/aim_sdk/oauth.py` | 349-358, 386-401, 448-454, 456, 484-486 |
| F16 | The Python lock is `flock`, and on Windows a lock of one byte. A waiter gives up after 60 seconds. | `sdk/python/aim_sdk/credentials.py` | 62-65, 220-231 |
| F17 | The Python lock's own text: on Linux it does not keep a Python process apart from a Java process. | `sdk/python/aim_sdk/credentials.py` | 254-258 |
| F18 | Unless `AIM_KEY_STORE=file` is set, the Python SDK uses the system key store when one works. The file is then a reference with no token in it. | `sdk/python/aim_sdk/keystore.py` | 809-810, 1226-1255 |
| F19 | The Python loader looks at the record, then a legacy file, then a download's copy, and saves a legacy file or a copy as the record. | `sdk/python/aim_sdk/credentials.py` | 317-354, 376-388 |
| F20 | The Python SDK takes a file for a sign-in when it has the key `refreshToken` or `refresh_token`. | `sdk/python/aim_sdk/credentials.py` | 180-182 |
| F21 | `aim-sdk logout` posts the server's logout, deletes the stored record, clears the legacy file and removes the lock file. When the server did not confirm, it says that the machine is signed out locally only. | `sdk/python/aim_sdk/cli.py` | 1123-1166 |
| F22 | The Java loader takes environment variables first, then the file under the home folder, then a legacy file and copies, which it saves as the record. | `sdk/java/src/main/java/org/opena2a/aim/credentials/CredentialManager.java` | 198-260 |
| F23 | The Java SDK takes a file for a sign-in when it has the key `refreshToken` or `refresh_token`, or a client id. | `sdk/java/src/main/java/org/opena2a/aim/credentials/CredentialManager.java` | 163-179 |
| F24 | The Java lock is a record lock on the lock file. Its own text: on Linux it does not keep a Java process apart from a Python process. | `sdk/java/src/main/java/org/opena2a/aim/credentials/CredentialManager.java` | 533-536, 577-617 |
| F25 | The Java refresh runs under its lock: it reads the file again, uses a stored pair, and otherwise presents the stored token to the refresh route. | `sdk/java/src/main/java/org/opena2a/aim/client/AIMClient.java` | 913-926, 985-1004 |
| F26 | The Java SDK has no sign-in and no sign-out request. | search 4 | |
| F27 | The TypeScript reader of the shared file only reads: it makes no folder, writes and moves no file, takes no lock and sends nothing. It reads one path. | `sdk/typescript/src/auth/sdk-credentials.ts` | 7-8, 62-65 |
| F28 | A file with neither `refreshToken` nor `refresh_token`, which a reference is, gives the answer "not signed in". | `sdk/typescript/src/auth/sdk-credentials.ts` | 130-136 |
| F29 | The command the TypeScript reader names for signing in is the Python SDK's. | `sdk/typescript/src/auth/sdk-credentials.ts` | 24-25 |
| F30 | The token request of the TypeScript SDK is an agent's own, signed with its key, at the token route. | `sdk/typescript/src/auth/oauth.ts` | 5-7, 15, 92, 113 |
| F31 | No source line of the TypeScript SDK names the refresh route, a device route or the logout route, and no source file but the reader's own names the reader. | searches 1 and 3 | |
| F32 | The TypeScript SDK has no `secure()`. | search 2 | |
| F33 | The TypeScript package ships one command, names the Node versions it runs on, from 20.19, and declares five dependencies. | `sdk/typescript/package.json` | 31-33, 77-86 |
| F34 | The `fs` module of Node has no `flock`. It has the calls the rule needs: rename, make a folder, list a folder, remove, flush. | the command below | |
| F35 | The TypeScript reader's own text: a caller that sends a token to the stored address holds the checks the Python SDK makes before a request, such as refusing an address with a user name or password. | `sdk/typescript/src/auth/sdk-credentials.ts` | 14-16 |
| F36 | The text at the head of one source file of the TypeScript SDK says that its code writes a file of mode 0600 under the folder `.aim` of the home folder, and makes that folder with mode 0700. | `sdk/typescript/src/cli/init.ts` | 16-19 |
| F37 | Before it starts a sign-in, `aim-sdk login` sends the server address one request with a limit of 5 seconds, and starts no sign-in when no answer comes. | `sdk/python/aim_sdk/cli.py` | 158, 408-421, 830-840 |
| F38 | The server's other sign-in routes are a local login with an email address and a password, and a sign-in through an organisation's identity provider, whose callback takes what the provider sent the dashboard back with. | `apps/backend/cmd/server/main.go` | 2075, 2078-2084 |
| F39 | A sign-in from `aim-sdk login` lasts until `JWT_SESSION_MAX_AGE` after the sign-in, 8 hours by default, however often it is refreshed. From then on its refresh token is refused, and so are its access tokens. The server counts this age for every refresh token of a login pair. | `docs/security/token-rotation.md` and `apps/backend/internal/infrastructure/auth/jwt.go` | 47-49 and 105-106, 184-198 |
| F40 | The device sign-in mints its pair as a login pair, whose refresh token records the time of the sign-in and whose access token carries the same time. | `apps/backend/internal/application/device_auth_service.go` and `apps/backend/internal/infrastructure/auth/jwt.go` | 204-210 and 505-509 |
| F41 | The refresh route answers a token whose sign-in is past the maximum age with status 401, as it answers an expired token. It does so before it mints a pair, and so before the retirement of F3. | `apps/backend/internal/interfaces/http/handlers/auth_refresh_handler.go` | 421-432, 465-466 |
| F42 | Every refusal the refresh route gives a token has status 401. Its two other answers without a pair are status 400, to a request it cannot read or that holds no token, and status 403, to an account that must change its password first; both stand before the mint. | `apps/backend/internal/interfaces/http/handlers/auth_refresh_handler.go` and `apps/backend/internal/interfaces/http/middleware/password_change.go` | 320-332, 346-471, 493-498, 564-568 and 21-28 |
| F43 | The strict rate limit counts the requests of one user or one client address by the minute, and answers a request over its limit with status 429. | `apps/backend/internal/interfaces/http/middleware/rate_limit.go` | 142-163 |

The searches were made in the tracked files of that commit.

- **Search 1.** The texts `auth/refresh`, `oauth/device` and `auth/logout`, in the files under `sdk/typescript/src` whose names do not hold `.test.`: no line.
- **Search 2.** The text `secure(`, in the files under `sdk/typescript/src` and in `sdk/typescript/README.md`: no line.
- **Search 3.** The text `readSdkCredentials`, in the files under `sdk/typescript/src` whose names do not hold `.test.`: one line, in the reader's own file.
- **Search 4.** The texts `oauth/device` and `auth/logout`, in the files under `sdk/java/src/main/java`: no line.
- **The command.** One line of Node, version 26.13.1, printed the type of `fs.flock`, which was `undefined`, and of `fs.renameSync`, `fs.mkdirSync`, `fs.readdirSync`, `fs.rmSync` and `fs.fsyncSync`, which were each `function`. The oldest Node version the package runs on (F33) was not at hand; row T1 runs the same check there.
