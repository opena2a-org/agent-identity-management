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

- A token is **presented** when a request that carries it to the server's refresh route is started. The rule does not judge how far a started request got.
- A **pair** is an access token and a refresh token that the server answered together.
- A **holder** is the one process that may present a token at that moment.

Sections 2 to 4 hold the decision and its rule. Sections 1 and 8 are the evidence for them.

## 1. The facts that decide

Each statement about today's code has a number, F1 to F45. Section 8 lists each with its file and lines. Nothing but two checks of the Node standard library were run for this note (F34, F45).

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
- Logout with a refresh token ends the family of that token (F11), also when the server has retired that token already (F44). So signing out of one family leaves the other signed in.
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
| A crashed holder does not block others for long | Yes. At each call a waiter gives up after 20 seconds at most and sends nothing. The sign-in is then made again, also when the holder ended before it sent anything; no holder is ever passed over. | Nothing is held. | Only with a rule that judges a holder dead. That judgement is where the earlier draft's holes began. |
| Linux, macOS and Windows with the standard library alone | Yes: make a folder, rename a file, rename a folder, read, write, list, delete (F34). | Yes. | Yes, but only with a lock made by creating something, which the system does not let go when its holder dies (F34). |
| What the user must do | One more sign-in each time a sign-in ends, after 8 hours by default (F39), and one more sign-out. | One sign-in each time, with `aim-sdk login`. Keep a Python or Java process refreshing, with the file store. | One sign-in each time, with `aim-sdk login`. Replace every SDK on the machine first. |
| Build tasks | 7 (section 6): six in one language, and one of server tests. | 2: read the stored pair, and say what to do when there is none. | 18 in the earlier draft, across three languages. |

Option (b) alone gives no sign-in that keeps working: on a machine that runs only TypeScript no process refreshes, and with the system key store there is nothing to read (F18, F28).

## 3. The recommendation

**Option (c): the TypeScript SDK keeps a sign-in of its own, in a place of its own, and only TypeScript processes share it.** The view this note was asked to confirm or overturn is confirmed: reading the code shows that a sign-in of its own needs no new server route (F7 to F11).

The reasons:

- The five kinds of hole all need something shared across runtimes: a record, a lock, a copy, a key store. Under (c) the TypeScript SDK shares none of them, so those holes have nothing to open in. Section 4.4 goes through the five.
- The rule fits in eight steps. It asks no process id and makes no guess whether another process is alive, and a clock decides only how long a process waits or holds back. The sign-in stands under one name, so no step chooses among several. Each of the five failures of section 4.3 is settled by one step.
- No installed SDK has to change. A file is a sign-in to the Python and Java loaders only by its keys (F20, F23), and the record has none of them (section 4.1).
- When the rule does give up, the cost is one language's sign-in, which is one approval in a browser. Under (a) the same choice would cost all three languages their sign-in at once.

What is given up:

- The developer signs in for TypeScript as well, and signs out of it as well. This is not paid once: every sign-in ends 8 hours after it was made by default (F39), so a developer who uses the TypeScript SDK beside another approves two codes each time, where options (a) and (b) ask for one. That second approval is the lasting price of (c). It does not change the choice: a sign-in ends in the same way under all three options, option (b) still gives no sign-in where only TypeScript runs, and option (a) still shares one token among three runtimes. The server then holds two token families for that developer and machine (F10).
- A refresh that was begun and not finished costs a new TypeScript sign-in. That is a refresh whose end is not known: its request was started, and then no connection was made, the connection was lost, or the answer was an error from the server's side. It is a holder that ended while it held the token, before its request or after it. And it is a holder that could not write as long as it ran: a pair it could not store, or a taken file it could not rename back. The rule does not try to recover that sign-in, because recovering it is where a second presentation would come from: no process can know of another that it sent nothing.
- The record is a file that only its owner can read. The TypeScript SDK does not use the system key store.
- The gap between Python and Java on Linux (F17, F24) stays as it is. This note does not close it; open question 6 asks whether each of them should get a sign-in of its own in the same way.

Option (b) is not needed as a step before (c). Option (a) is withdrawn.

## 4. The rule, for option (c)

### 4.1 The place

- **The folder.** A folder named `typescript` inside the folder `.aim` of the home folder, made with mode 0700. Nothing but the TypeScript SDK reads or writes it.
- **The sign-in folder.** The one folder named `sign-in` inside the folder, mode 0700. It is one name, so the machine holds one TypeScript sign-in or none, and no step chooses among several.
- **The id folder.** The one folder inside the sign-in folder, mode 0700. Its name, `<id>`, is random characters made at the sign-in. Every path of the steps goes through it. So a path that a process made for one sign-in leads nowhere when that sign-in is gone, whatever stands under the name `sign-in` by then.
- **The record.** The file `record.json` in the id folder, mode 0600. It holds the server address, the refresh token, the access token and the time the access token ends. The two tokens stand under keys of the TypeScript SDK's own, `signInRefreshToken` and `signInAccessToken`. It holds none of the keys by which the Python and Java loaders take a file for a sign-in (F20, F23), so a copy of it under any name is not a sign-in to them.
- **A taken file.** The record under the name `taken-<t>-<r>.json`, while one process holds its token. `<t>` is the time it was taken and `<r>` is random.

So the path of the record is, from the home folder: `.aim`, then `typescript`, then `sign-in`, then `<id>`, then `record.json`. Step 8 says how a sign-out removes it.

**Signing in** is the device sign-in of F7. When the pair has arrived, the command does three things in this order.

- It signs out by step 8, which takes away the sign-in folder that is there, when one is.
- It writes the record into a new folder with its id folder, under a name that no step reads.
- It renames that folder to `sign-in`. A sign-in folder so appears whole or not at all.

The file system refuses to rename a folder onto one that is not empty (F45). So a sign-in folder that is there is never replaced and never joined by a second one: a new sign-in gets the name only after the one before it was taken away. When step 8 cannot take the old sign-in folder away, or the rename is refused, the command posts the logout for the pair it holds, deletes the folder it made, says that it did not sign the machine in, and ends with exit code 1. The machine then keeps the one sign-in that stands under the name, and gets no second one. A command that is stopped between the first of the three things and the last leaves the machine signed out.

### 4.2 The steps

Four sentences hold at every step.

- A refresh token is in one place: the record, or one taken file. It gets from one to the other by a rename. Nothing copies it.
- Only the process whose rename made a taken file reads it, and it presents the token it read there once.
- A taken file becomes the record again only when its token was not presented, or when the request was refused.
- A holder that is still running leaves its taken file by step 6 and in no other way. Whatever stops it before its request is started, an error of any kind among them, is the case "no token presented" of step 6b: the file goes back by a rename, which needs no read.

A process that needs an access token does this, from step 1 at every call. It keeps no token from one call to the next, except a pair that step 6a could not store, and it drops that pair when step 1 does not find the id folder the pair came from.

1. **Find.** List the sign-in folder. With no sign-in folder, or with anything in it but one id folder, say "not signed in" with the sign-in command, and send nothing. Every path of the steps below goes through the id folder found here.
2. **Use what is fresh.** Read the record. When its access token has more than 60 seconds left, use it and stop. Reading takes nothing and writes nothing. With no record in the id folder, go to step 7. When the record is there and cannot be read, say so and stop: nothing is taken.
3. **Ask first.** Nothing is taken yet. Make the checks of the address that the Python SDK makes before a request (F35); when one fails, say so and stop. Then send the server one request that carries no token, with a limit of 5 seconds, as `aim-sdk login` does before it starts a sign-in (F37). When no answer comes, or the answer has a status of 500 or more, say that the server cannot be reached now and that the sign-in is kept, and stop. Nothing was taken, so nothing has to be given back.
4. **Take.** Rename `record.json` to `taken-<t>-<r>.json`. The file system gives a rename of one name to one process. A process whose rename fails is not the holder: go to step 7.
5. **Read what was taken, and present once.** Read the taken file, and from here on use only what it holds, never what step 2 read. When its access token is fresh, another process refreshed in between: give the file back by step 6b and use that token. Otherwise send one request to the refresh route with the taken refresh token, with a limit of 10 seconds for the answer. Nothing but this one read stands between the take and the request. When the read fails, or anything else stops the holder before the request is started, no token was presented: go to step 6b.
6. **Settle by the answer.**
   - **6a. A pair.** Write a new record, with the tokens of the answer, to a file of another name in the id folder, flush it, and rename it to `record.json`. Then delete the taken file; one that is left beside a record is read by nobody. When the write or the rename fails, keep the pair in memory, use its access token, and leave the taken file where it is. The holder may try this store again, and stores nothing else. When it fails because the id folder is not there any more, the machine was signed out (step 8): store nothing and say "not signed in".
   - **6b. A refusal, or no token presented.** A refusal is an answer with a status from 300 to 499: the request was turned down or sent elsewhere, by the route before a retirement or in the place of one (F3, F4), by the rate limit that stands before the route (F12, F43), or by whatever stands in front of the server. A redirect is not followed. Rename the taken file back to `record.json`. When that rename fails because the id folder is not there any more, the machine was signed out (step 8): say "not signed in". When it fails for another reason, say so; the file stays this holder's own, and the holder tries the rename again before anything else at its next call. Otherwise, what the process does next depends on what was answered.
     - **Status 401.** This is how the route refuses a token, at the end of a sign-in as well (F41, F42). Say that the server refused the sign-in and name the sign-in command. This process does not take that token again, as a Python process does not after a 401 today (F15).
     - **Any other status of the range**, the 429 of the rate limit among them (F43). The request was turned down, and nothing was said against the token. Say that the server did not take the request now, with its status and its words, and that the sign-in is kept; name no sign-in command. For one minute, the time the rate limit counts by (F43), this process does not take the token: a call that comes to step 3 in that minute says the same and sends nothing. After it the process takes the token again when it needs one.
     - **No token presented.** Say what stopped the request, and that the sign-in is kept.
   - **6c. Anything else after the request was started.** That is no answer within the limit, a connection that was cut or could not be made, an answer that cannot be read as a pair, or an answer with a status of 500 or more, which can come from something in front of the server after the server did its work. Leave the taken file where it is. Say that the sign-in must be made again, and name the command. Nobody presents that token again.
7. **Wait.** A process that is not the holder reads the id folder every 100 milliseconds, for 20 seconds at most, which is twice the limit of the one request a holder makes. When a record is there, go to step 2; in one call a process comes to step 4 twice at most. When the id folder is not there any more, the machine was signed out: say "not signed in". When no record came, say that another process was renewing the sign-in and did not finish, name the sign-in command, and send nothing. A waiter looks for the record and for nothing else. It opens no taken file and judges by no taken file's name or time, so one that step 6a left behind changes nothing for it. The time in a taken file's name is there for a person who looks into the folder; no step reads it.
8. **Sign out.** Rename the sign-in folder to a new name that no step reads; with no sign-in folder there is nothing to rename. That one rename signs the machine out: from that moment no process finds a sign-in, no holder can store into it, and nothing older stands under a name that a step looks for. Then post the server's logout with the refresh token of the record, or of a taken file when there is no record. Every token in the folder is of the one family of that sign-in, and the logout ends the family also when the server has retired the token it is given (F11, F44). Then delete the renamed folder. Treat in the same way every other folder that stands in the folder under a name that no step reads: rename it once more, post the logout, delete it. Such a folder was left by a command that was stopped, or it belongs to a command that runs at the same moment. One rename decides between the two commands, and the one that loses the folder says that it did not finish, as section 4.1 says of a sign-in. When the sign-in folder cannot be renamed, say that the machine is not signed out and end with exit code 1.

Time decides only how long a waiter waits and how long a process that was turned down holds back. It never decides who may present, and it never decides which sign-in is the machine's: one name does.

Step 6b is why a refusal removes nothing. The route refuses in the same words when its own store is not answering (F5), and a rule that dropped the token then would be the first of the five holes again. So a token refused with status 401 stays in the record, and each process presents it once more at most. When the refusal was a lasting one, those presentations are refused as well. An answer with another status of the range was no judgement on the token, so no process leaves the token for it: a rate limit that is over, or a fault in front of the server that is mended, gives every process its sign-in back with nothing done by the developer.

Step 6c is the other side. Where the end of an exchange is not known, the server may have retired the token, so it is not presented again, and the cost is a new sign-in. The rule counts a request as such an exchange from the moment it is started, and does not judge how far it got. Step 3 asks first so that a server that is down does not put a process there. It asks before the take, so that no process holds a token while it waits for that answer.

One cost is left that no step takes away. A holder that ends between its take and its settling, because it is stopped or the machine goes down, leaves its taken file, and no other process gives that file back, whether the token in it was sent or not. To give it back, a process would have to judge that the holder is gone and that it sent nothing, and that judgement is where the earlier draft's holes began. So the cost is a new sign-in, also when the token was never sent. The steps keep this case narrow: one read stands between the take and the request, and a holder that is still running gives the file back whenever no token was presented.

A stricter rule, the same token never twice whatever the answer, cannot hold on a server that hands the presented token back (F2, F4).

### 4.3 Five failures, walked

| failure | what the steps do | a retired token presented again? | what it costs |
| --- | --- | --- | --- |
| Two processes at once | Both reach step 4. One rename succeeds. The other process waits by step 7 and reads the new record. | No. One process holds the token. | Nothing. |
| A write that fails | Step 6a: the new pair stays in the holder's memory. The taken file is not renamed back after an answer with a pair, so the retired token never returns to the record. Other processes give up by step 7. A rename back that fails (step 6b) leaves the token with its holder in the same way, to be tried again. | No. | A new sign-in, unless the holder's next try succeeds. |
| A holder that stalls before its request | The token is in its taken file, which no other process reads. Others give up after 20 seconds and send nothing. When the holder goes on, it presents once and settles by step 6. When it never goes on, the taken file stays, although its token was not sent (section 4.2). | No. | Others see one error until the holder has stored. A new sign-in when the holder ended. |
| A holder that stalls after the answer | The same as the row above: the record is absent until the holder stores by step 6a. When it never does, the taken file stays and step 7 names the sign-in command. | No. | An error until the holder stores, or a new sign-in. |
| Logout during a refresh | Step 8 renames the sign-in folder, the one name. The holder's paths go through an id folder that is not there any more, so its store of step 6a and its rename of step 6b fail and it stores nothing, also when a new sign-in stands under the name by then. The logout ends the family on the server, with a token the refresh has retired as well (F11, F44). No older sign-in is left to be found: there was one name. Each later call of each process starts at step 1 and finds none. | No. | Nothing: the machine is signed out, as asked. |

### 4.4 The five earlier kinds of hole

| the hole | why it has nothing to open in |
| --- | --- |
| A short server outage removes a good sign-in | A refusal gives the record back unchanged (step 6b). A server that is down or cannot be reached is asked first, before anything is taken, and is sent no token (step 3). A token stays taken in two cases only: its request was started and ended in neither a pair nor a refusal (step 6c), where the server may have retired it (F3), or its holder ended before it settled (section 4.2). A server that is down is in neither case, unless it goes down between its answer to the first request and the request that follows at once. |
| A process that stood still writes a retired token back | The record is written in two ways only: a new record after an answer with a pair, and a taken file renamed back when its token was not presented or was refused. A token held in memory is never written and never presented (step 5). |
| A copy or a legacy file is adopted again | The TypeScript SDK reads its sign-in under one name and adopts no file. No step chooses among several folders or falls back to an older one: a sign-in gets the name only after the one before it was taken away (section 4.1), and what a stopped command leaves stands under a name that no step reads. The record is not a sign-in to the other loaders (section 4.1). |
| A read of the key store rewrites the record | No key store and no lock of today is used. |
| A delete removes another program's file | Sign-out renames folders inside the TypeScript SDK's own folder only, and deletes only what it renamed. A sign-in command whose new folder was taken in that way stores nothing and says so (section 4.1). |

## 5. What stays possible, and the sentence for the READMEs

In plain words:

- Every sign-in ends. It lasts 8 hours by default, however often it is refreshed, and the time is the server's setting (F39). The rule does not count it. It learns the end from the server: the refresh is refused with status 401 (F41), and step 6b names the sign-in command. The server also refuses an access token of that sign-in (F39), which step 2 can still take for fresh until that token's own end; open question 10 asks what `secure()` says then. A TypeScript program that runs longer than a sign-in lasts needs a person to approve a code again. None of the three options changes this.
- A refresh that was begun and not finished ends the TypeScript sign-in on that machine. Its end is not known: its request was started and then made no connection, was cut off, or was answered with an error from the server's side. Or its holder ended while it held the token, before its request or after it: no other process can know which, so none gives the token back, although a token that was never sent would still be good. Or its holder could not write as long as it ran: the new pair could not be stored, or the taken file could not be renamed back. The developer signs in again. This is the price of never presenting such a token again and of never passing over a holder.
- A token the server refused with status 401 stays in the record, and each process presents it once more at most (step 6b). No SDK can tell a lasting refusal from one that passes (F5). After a lasting one, each of those presentations is refused again. After one that passes, a process that was refused has left a good token, as a Python process does today (F15). It has the sign-in again when another process has stored a new pair, or when it is started again.
- While the server turns requests down with another status, such as the 429 of its rate limit (F43), each process presents the token once a minute at most and says that the sign-in is kept (step 6b).
- A slow holder looks like a dead one to a waiter. A waiter can report an error although the holder stores a moment later. The next call works. After a holder that died, each call of another process waits its 20 seconds before it names the sign-in command, until the sign-in is made again: no waiter judges a holder by its taken file, so none can give up sooner.
- A copy of the sign-in folder made outside the SDK, such as one restored from a backup or built into an image, is a second holder of one token. The server's rule then ends that family (F1). This is the case no SDK can see, so each machine signs in for itself.
- The rule leans on the file system giving one rename to one process, and on its refusing to rename a folder onto one that is not empty (F45). Open questions 3 and 4 ask about home folders on a network file system and about Windows.
- A sign-out that does not reach the server, or that finds no token it can read in the folder it took away, removes the sign-in from the machine and leaves the family alive on the server until that sign-in ends by its age (F39). The command says so, as `aim-sdk logout` does today (F21). On a server without Redis a logout cannot revoke a sign-in at all (F2).
- A sign-in or sign-out command that is stopped half-way never leaves a second sign-in, and never an older one that a step finds again: there is one name. Stopped after its rename, it leaves a folder under a name that no step reads, and the next sign-in or sign-out command signs out of that folder and deletes it (step 8). A sign-in command that is stopped before it put its folder in place leaves the machine signed out.
- Whoever can read the home folder as the developer can read the record, as with the file store of today (F18).
- The Python and Java SDKs are as they were, with the gap of F17 and F24 on Linux.

The sentence for the READMEs:

> The TypeScript SDK keeps its own sign-in on this machine. Sign in with the TypeScript SDK even when `aim-sdk login` was already run for the Python or Java SDK, and sign out of each separately. Like the sign-in of `aim-sdk login`, it ends 8 hours after it was made unless the server sets another time, however often it is refreshed, and the SDK then asks you to sign in again. It asks the same when a process that was renewing the sign-in was cut off or ended before it had finished; it does not present a refresh token again once the server may have replaced it.

## 6. Build order

One row is one pull request. A file marked NEW does not exist yet. Rows T1 and B1 need no other row.

| row | what | needs | files | the test that fails before and passes after |
| --- | --- | --- | --- | --- |
| T1 | The place and its reader: steps 1 and 2, the modes, the answer "not signed in". No request. | | sdk/typescript/src/auth/own-sign-in.ts (NEW) and its test (NEW) | A record under a temporary home is found and read. The folders and the record are made with modes 0700 and 0600. The record holds none of the keys of F20 and F23. With anything but one id folder in the sign-in folder the answer is "not signed in". |
| T2 | Take, give back and store: step 4, the read of step 5 and step 6, with no request. | T1 | the file of T1, and a test that starts processes (NEW) | Twenty processes started together try to take one record, and exactly one has a taken file. A holder that cannot read what it took leaves a record. A store into a sign-in folder that was renamed away fails and leaves no file, also when a new sign-in folder stands under the name. |
| T3 | The first request, the one presentation and the wait: steps 3, 5 and 7, against a server the test starts. | T2 | sdk/typescript/src/auth/own-sign-in-refresh.ts (NEW) and its test (NEW) | The test server counts each token. After a pair, after an answer of status 500 to the token and after a cut connection, it never sees that token again. When the first request got no good answer, the record was never renamed. After a refusal the record is unchanged. After an answer of status 401 the same process sends that token no more. After one of status 429 it names no sign-in command and sends the token again, a minute later and not before. A waiter returns within 21 seconds and sends nothing. With an old taken file left beside the record, the waiter of a later refresh still waits, and reads the new record. |
| T4 | The sign-in by the device routes and the sign-out of step 8, as commands. | T1 | sdk/typescript/src/cli/sign-in.ts (NEW), `sdk/typescript/package.json` | After a sign-in there is one sign-in folder with one record: also when one was there before and when two sign-ins run at once. A sign-in command stopped at any point leaves one sign-in folder or none. On each of the three systems a folder is not renamed onto a sign-in folder that is there (F45). After a sign-out no step finds a sign-in, whatever an earlier command left behind, and a folder left by a stopped command is signed out and deleted. A sign-out while a refresh is held leaves no sign-in folder, and the refresh stores nothing. |
| T5 | `secure()` in TypeScript takes its access token by steps 1 to 7. | T3, T4, and the task that gives the TypeScript SDK a `secure()` (F32) | named by that task | A program that calls it twice at once on a machine with one record makes one refresh request. After a sign-out, the next call of a program that is still running says "not signed in". |
| B1 | Server tests that hold what the rule leans on. The order of the refresh route (F3, F4): a token the route refused while its store did not answer (F5) is accepted when it is presented again. The logout (F44): a logout with a refresh token the server has retired ends that token's family. The server's code does not change. | | `apps/backend/internal/interfaces/http/handlers/auth_refresh_handler_test.go`, `apps/backend/internal/infrastructure/auth/jwt_family_test.go` | The tests are new and pass on today's code. They are there to fail on a later change that retires a token and then refuses, or that turns a retired token away at logout. |
| D1 | The READMEs carry the sentence of section 5, and the reader of the shared file stays a reader. | T4 | `sdk/typescript/README.md`, `sdk/python/README.md`, README.md | A docs test fails while the TypeScript README lacks the sentence, its words on the end of a sign-in among them, and while a TypeScript source line presents the refresh token of the shared file. |

## 7. Open questions

| no. | the question | who can answer it |
| --- | --- | --- |
| 1 | What is the TypeScript sign-in command called, and does `secure()` start the device sign-in itself when no record is found, as the Python `secure()` does (F14)? | The maintainers of the TypeScript SDK, with whoever builds its `secure()`. |
| 2 | Is every refusal of the refresh route, an answer with a status from 300 to 499, given before the retirement or in its place? As read, yes (F3, F4, F42). Row B1 holds it with a test. | The maintainers of the server. |
| 3 | Does every file system a home folder stands on give one rename to one process, a network file system among them? Where one does not, should the SDK refuse to store a sign-in there? | The maintainers of the TypeScript SDK, with a test on each of the three systems. |
| 4 | On Windows, can a folder be renamed while another process has a file in it open, is a rename of a folder onto one that is not empty refused as on macOS (F45), and what stands in the place of the modes 0700 and 0600? Where the sign-in folder cannot be renamed, the commands say so and end with exit code 1 (section 4.1, step 8), and leave no second sign-in. | The maintainers of the TypeScript SDK, with a test on Windows. |
| 5 | Two cases cost a new sign-in although the token did not reach the server: a holder that ended before its request, and a request that was started and made no connection (step 6c). Should a later version give such a token back? This note does not, because it would have to judge another process, or how far a started request got. | The maintainers of the TypeScript SDK. |
| 6 | Should the Python and the Java SDK each get a sign-in of their own in the same way, which would close the gap of F17 and F24? | The project lead, with the maintainers of the two SDKs. |
| 7 | Should the device sign-in of the TypeScript SDK send a client id of its own (F8)? | The maintainers of the server and of the TypeScript SDK. |
| 8 | Are 5, 10 and 20 seconds the right limits for the first request, the answer and the wait? | The maintainers of the TypeScript SDK. |
| 9 | Which of the requests the server answers today should step 3 ask first with, so that a good answer shows that the refresh route can be reached? `aim-sdk login` asks the server address itself (F37). | The maintainers of the server. |
| 10 | After the end of a sign-in the server refuses an access token that step 2 still takes for fresh (F39). What does `secure()` say when a request is refused in that way, and for which requests does a running program need the sign-in at all once its agent is registered? | The maintainers of the TypeScript SDK, with whoever builds its `secure()`. |

## 8. Where each statement was read

Every statement of this page about what the code does today is one of F1 to F45. Each was read at commit `9b3a64fbd16fc1647ff1fd1e0964a325612f79ff`, at the file and the lines below. F26, F31 and F32 rest on searches, and F34 and F45 each on one command that was run; they are described under the table.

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
| F11 | Logout with a refresh token revokes that token and the whole family it belongs to, which is every refresh token of that sign-in. | `apps/backend/internal/interfaces/http/handlers/auth_handler.go` and `apps/backend/internal/infrastructure/auth/jwt.go` | 336-337 and 298-324 |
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
| F34 | The `fs` module of Node has no `flock`. It has the calls the rule needs: rename, make a folder, list a folder, remove, flush. | the first command below | |
| F35 | The TypeScript reader's own text: a caller that sends a token to the stored address holds the checks the Python SDK makes before a request, such as refusing an address with a user name or password. | `sdk/typescript/src/auth/sdk-credentials.ts` | 14-16 |
| F36 | The text at the head of one source file of the TypeScript SDK says that its code writes a file of mode 0600 under the folder `.aim` of the home folder, and makes that folder with mode 0700. | `sdk/typescript/src/cli/init.ts` | 16-19 |
| F37 | Before it starts a sign-in, `aim-sdk login` sends the server address one request with a limit of 5 seconds, and starts no sign-in when no answer comes. | `sdk/python/aim_sdk/cli.py` | 158, 408-421, 830-840 |
| F38 | The server's other sign-in routes are a local login with an email address and a password, and a sign-in through an organisation's identity provider, whose callback takes what the provider sent the dashboard back with. | `apps/backend/cmd/server/main.go` | 2075, 2078-2084 |
| F39 | A sign-in from `aim-sdk login` lasts until `JWT_SESSION_MAX_AGE` after the sign-in, 8 hours by default, however often it is refreshed. From then on its refresh token is refused, and so are its access tokens. The server counts this age for every refresh token of a login pair. | `docs/security/token-rotation.md` and `apps/backend/internal/infrastructure/auth/jwt.go` | 47-49 and 105-106, 184-198 |
| F40 | The device sign-in mints its pair as a login pair, whose refresh token records the time of the sign-in and whose access token carries the same time. | `apps/backend/internal/application/device_auth_service.go` and `apps/backend/internal/infrastructure/auth/jwt.go` | 204-210 and 505-509 |
| F41 | The refresh route answers a token whose sign-in is past the maximum age with status 401, as it answers an expired token. It does so before it mints a pair, and so before the retirement of F3. | `apps/backend/internal/interfaces/http/handlers/auth_refresh_handler.go` | 421-432, 465-466 |
| F42 | Every refusal the refresh route gives a token has status 401. Its two other answers without a pair are status 400, to a request it cannot read or that holds no token, and status 403, to an account that must change its password first; both stand before the mint. | `apps/backend/internal/interfaces/http/handlers/auth_refresh_handler.go` and `apps/backend/internal/interfaces/http/middleware/password_change.go` | 320-332, 346-471, 493-498, 564-568 and 21-28 |
| F43 | The strict rate limit counts the requests of one user or one client address by the minute, and answers a request over its limit with status 429. | `apps/backend/internal/interfaces/http/middleware/rate_limit.go` | 142-163 |
| F44 | A refresh token the server has retired is still accepted at logout: the logout keeps the mark of the retirement that came first, and then revokes the family of the token. | `apps/backend/internal/infrastructure/auth/jwt.go` | 316-323, 357-361 |
| F45 | Node refuses to rename a folder onto a folder that is not empty, and to write a file under a folder that is not there. Read on macOS only. | the second command below | |

The searches were made in the tracked files of that commit.

- **Search 1.** The texts `auth/refresh`, `oauth/device` and `auth/logout`, in the files under `sdk/typescript/src` whose names do not hold `.test.`: no line.
- **Search 2.** The text `secure(`, in the files under `sdk/typescript/src` and in `sdk/typescript/README.md`: no line.
- **Search 3.** The text `readSdkCredentials`, in the files under `sdk/typescript/src` whose names do not hold `.test.`: one line, in the reader's own file.
- **Search 4.** The texts `oauth/device` and `auth/logout`, in the files under `sdk/java/src/main/java`: no line.
- **The first command.** One line of Node, version 26.13.1, printed the type of `fs.flock`, which was `undefined`, and of `fs.renameSync`, `fs.mkdirSync`, `fs.readdirSync`, `fs.rmSync` and `fs.fsyncSync`, which were each `function`. The oldest Node version the package runs on (F33) was not at hand; row T1 runs the same check there.
- **The second command.** One line of Node, version 26.13.1, on macOS, in a temporary folder. A rename of a folder that holds a file onto another folder that holds a file was refused with the code `ENOTEMPTY`, and the folder that was there kept what it held. A write of a file under a folder that does not exist was refused with the code `ENOENT`. Linux and Windows were not at hand; row T4 runs the same on each.
