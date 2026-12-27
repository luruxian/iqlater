# IQLater User Guide

IQLater is where your company uses AI. You can chat with AI, connect the company's AI to the tools you already use, and see how much you have used and spent.

> A "Project" on screen means a department. If you belong to several, check which one is selected first. Each department's costs are counted separately.

## Find your way around

- **Top:** switch between the "Admin", "Project" and "Plugins" areas. Inside "Project" you can also switch departments. On a computer, language and light or dark mode are at the top right.
- **Left:** the menus for the current area. See [What each menu does](#what-each-menu-does).
- **Account menu:** edit your profile and password, customize the menu, or sign out.

People see different menus depending on the permissions they were given. Most employees see only the "Project" area. You can hide menus you rarely use with the customize option in the account menu, and bring them back at any time.

## Everyone

New here? Follow this chart:

```mermaid
flowchart TD
    A["Open the registration link and sign up"] --> B["Sign in and check the department at the top"]
    B --> C{"Where do you want to use AI?"}
    C -->|"In the browser"| D["Open Playground, choose a model and ask"]
    C -->|"In my own tools"| E["Open API Keys, create a key and add it to the tool"]
    D --> F["Check your spending in Usage Statistics"]
    E --> F
```

### Sign in for the first time

1. Open the registration link from your administrator and fill in your details.
2. After that, sign in with your email and password.

If the link does not work or has expired, ask for a new one.

### Chat with AI

1. Go to **Project → Playground**.
2. Choose a "Channel" and a "Model". If you are not sure which, ask your department admin.
3. Type your question and press Enter. Press Shift + Enter for a new line.

You can add images or PDFs for the AI to read.

**Please note:**

- Refreshing the page clears the chat. Copy anything important first.
- After sending, wait for the answer. Clicking again may cancel it.
- AI makes mistakes. Check important figures and conclusions yourself.

### Use AI in other tools

Tools such as Claude Code and Codex need a "key" to use the company's AI. On screen it is called an **API Key**.

1. Go to **Project → API Keys → Create API Key**.
2. Give it a name you will recognize, choose the "Personal" type, and create it.
3. Copy the key and follow the usage examples on the page to add it to your tool. If you get stuck, ask a colleague or administrator.

**Treat a key like a password. Never share it or post it in a group chat.** If someone else uses your key, the cost counts as yours. If it leaks, disable it right away and create a new one.

### Check usage and cost

Go to **Project → Usage Statistics** to see how often you used AI, what it cost, your monthly budget and what you have spent.

A "token" is the unit AI uses to measure usage. Think of it as a word count: longer content uses more and costs more.

**Save money:** start a new chat when you change topic, send only what is needed, and do not use the most expensive model for simple questions.

### Change your password

Open the account menu, go to your account page, and change it in the lower part of the page.

## Department admins

| To do this | Do this |
|------|------|
| Invite someone | **Project → Users → Invite User**, create a link and send it. Developer is the usual role; Viewer can only look and cannot create keys |
| Set a personal budget | **Project → Usage Statistics**, click the person's "Budget" and enter a monthly amount. Clear it for no limit |
| Pause someone | **Project → Usage Statistics**, click "Suspend". This affects only your department; click "Restore" to undo it |
| Create a key for a member | **Project → API Keys → Issue Key for Member**. The key is shown only once, so copy it immediately and hand it over privately |

A personal budget is a hard limit. Use pauses automatically once spending goes over it:

```mermaid
flowchart TD
    A["Department admin sets a monthly personal budget"] --> B["Member uses AI normally"]
    B --> C{"Over budget this month?"}
    C -->|"No"| B
    C -->|"Yes"| D["Their use in this department pauses automatically"]
    D --> E["Admin raises the budget above the amount spent"]
    D --> F["Wait until next month"]
    E --> G["Use resumes; no new key needed"]
    F --> G
```

## Company admins

In **Admin → Projects** you can:

- **Set a department budget:** click the department's "Budget". A warning appears at 80%, and you can change that percentage.
- **Pause or resume a whole department:** open the "…" menu beside it and choose "Suspend calls" or "Resume calls".

**Going over a department budget only shows a warning. It does not stop anyone automatically.** To stop use, suspend the department yourself. This differs from personal budgets:

```mermaid
flowchart TD
    A["Company admin sets a monthly department budget"] --> B["Department uses AI normally"]
    B --> C{"How much is spent?"}
    C -->|"Below the warning level"| B
    C -->|"At the warning level, 80% by default"| D["A warning appears; use continues"]
    C -->|"Over budget"| E["Marked as over budget; use continues"]
    E --> F{"Admin decides"}
    F -->|"Keep going"| G["Raise the budget or leave it"]
    F -->|"Stop"| H["Choose Suspend calls; the whole department stops"]
    H --> I["Choose Resume calls to continue"]
```

## What each menu does

### "Project" area: everyday use

Employees see only their own keys, records and costs here. Department admins can see records for the whole department, which may include chat content, so do not send the AI private information unrelated to work.

#### API Keys

**What it is for:** managing the "keys" that let tools such as Claude Code and Codex use the company's AI.

**How to use it:**

- Click **Create API Key**. Create one key per tool and name it clearly, such as "My laptop - Claude Code". You can then see usage separately and disable just one if something goes wrong.
- The eye icon beside a key shows the full key and usage examples. The copy icon copies it.
- In the "…" menu on each row, "Token Usage" shows how much the key has used, "Disable" stops it for now, and "Enable" turns it back on.

```mermaid
flowchart TD
    A["Click Create API Key"] --> B["Enter a name and choose Personal"]
    B --> C["Copy the key and add it to your tool using the examples"]
    C --> D["Ask a test question in the tool"]
    D --> E{"Did it answer?"}
    E -->|"Yes"| F["Start using it"]
    E -->|"No"| G["Check the key is complete and enabled, and your budget is not used up"]
    G --> H["Still stuck? Send a screenshot to an administrator"]
```

Department admins see other types too. A "Service Account" key is for company software rather than a person. For normal use, choose "Personal".

#### Prompts

**What it is for:** standing instructions added to the department's chats automatically, so nobody has to retype them. For example: "Answer in formal English and say when you are unsure."

**How to use it:**

1. Click **Add Prompt** and enter a name and content.
2. Under "Injection Position", choose the start or end of the chat. The start is usual.
3. Add "Conditions" if it should apply only to certain models or keys. **Without conditions it applies to every chat in the department.**
4. After saving, check that it is enabled.

This is usually set by the department admin. It affects others, so agree on changes first.

#### Playground

**What it is for:** chatting with AI in the browser with nothing to install. Good for quick questions and for comparing models with the same question.

**How to use it:** choose a "Channel" and a "Model", then type and send your question.

- A **channel** is where the AI comes from; a **model** is the specific AI. Models differ in ability and price.
- "Temperature" controls how varied answers are: lower is steadier, higher is more varied. Leave it alone if unsure.
- "System Prompt" tells the AI its role, such as "You are a contract review assistant".
- Use "Retry Last Response" if an answer is poor, or "Clear Chat" to change topic. Retrying also costs money.

#### Requests, Traces and Threads: usage records

These menus show the same records at different sizes:

```mermaid
flowchart LR
    A["Thread: a whole conversation"] --> B["Trace: first round"]
    A --> C["Trace: second round"]
    B --> D["Request: one call to the AI"]
    B --> E["Request: another call to the AI"]
    C --> F["Request: one call to the AI"]
```

The AI may need several calls to answer one question, so seeing more requests than questions is normal.

| Menu | What you see | How to use it |
|------|------|------|
| Requests | Time, model, status, duration, cost and content of each call | Filter "Status" by failed to find errors quickly. In the details, "Conversation" is the easiest view. Department admins can also filter by "Employee" |
| Traces | The steps the AI took in one round | Open a record and follow the steps to find a slow or failed one |
| Threads | A whole conversation with its cost and usage | Turn on "High consumption only" to find costly conversations. Open one and look at "Context growth": rising bars mean a longer conversation and more expensive questions |

Playground chats do not currently appear in Threads. Look in Requests instead.

#### Token Diagnostics

**What it is for:** finding out why AI is slow or expensive. It shows what the usage went on, such as chat history, files or results returned by tools.

**How to use it:**

1. Choose a time range and, if needed, a model or client (the tool you use).
2. Switch lists: "Slowest" for slow rounds, "Most tokens" for expensive ones, "Most anomaly events" for problems.
3. Open a round to see where time and usage went, plus suggestions for improvement.

Viewing the analysis does not call the AI or cost anything.

Not sure which menu to open? Use this chart:

```mermaid
flowchart TD
    A{"What do you want to know?"} -->|"How much I spent"| B["Usage Statistics"]
    A -->|"Why something failed"| C["Requests: filter failed records"]
    A -->|"Which chat costs most"| D["Threads: high consumption only"]
    A -->|"Why it is slow or expensive"| E["Token Diagnostics"]
    A -->|"How the AI did it, step by step"| F["Traces"]
```

#### Usage Statistics

**What it is for:** checking usage, cost and budget. Employees see only themselves; department admins see all members.

**How to read it:**

| Column | Meaning |
|------|------|
| Requests, tokens, cost | Usage in the selected dates, which you can change at the top |
| Failed | Requests that did not succeed in the end |
| Retries | Extra attempts made by the system, not ones you resent |
| Budget | The most that can be spent each month. "Not set" means no limit |
| Spent this month, Usage | This month only, whatever dates are selected |

If you see "+N unpriced", some usage has no price yet and is missing from the amount spent. Tell your administrator.

Department admins can click "Budget" to change it, or use "Suspend" and "Restore" to control a member's use in the department.

#### Users

Usually visible only to department admins, for managing members.

**Invite someone:**

```mermaid
flowchart TD
    A["Click Invite User"] --> B["Choose a role, expiry and number of sign-ups"]
    B --> C["Create the link and send it privately"]
    C --> D["They open the link and sign up"]
    D --> E["Check that they appear in the member list"]
    E --> F["Set a personal budget in Usage Statistics"]
```

When inviting one person, keep the link limited to one sign-up for safety.

**Two different ways to stop someone:**

| Action | Where | Result |
|------|------|------|
| Deactivate account | Project → Users | They cannot sign in at all. Suitable when someone leaves |
| Suspend | Project → Usage Statistics | Pauses their AI use in this department only. They can still sign in and use other departments |

#### Roles

**What it is for:** deciding what a group of people can see and do, then assigning it to members instead of setting permissions one by one.

Three built-in roles are usually enough:

| Role | For | Can do |
|------|------|------|
| Admin | People who help run the department | Manage members, roles, keys and prompts |
| Developer | Most employees | Use AI, manage their own keys and see their own records |
| Viewer | People who only need to look | See prompts and their own records; cannot create keys |

Use "Create Role" only for a special combination, and grant only what the work needs.

### "Admin" area: company-wide settings

For company admins. Changes here affect many people, so ask a technical colleague if you are unsure.

To set up AI for the company the first time, follow this order:

```mermaid
flowchart TD
    A["Channels: connect an AI provider"] --> B["Test the channel"]
    B --> C{"Did the test pass?"}
    C -->|"No"| D["Check the provider key, address and account balance"]
    D --> B
    C -->|"Yes"| E["Set model prices and enable the channel"]
    E --> F["Models: add and enable the models to offer"]
    F --> G["Projects: create departments and set budgets"]
    G --> H["Invite members and choose department admins"]
    H --> I["Ask a question in Playground to confirm it works"]
```

#### Dashboard

**What it is for:** seeing the whole company's AI use at a glance: number of uses, success rate, cost, and usage by channel, model and user.

**How to use it:** check regularly for a sudden rise in cost or a clear drop in success rate. For cost, see which user or model is using the most. For success rate, check the services in Channels.

#### Projects

**What it is for:** managing the company's departments.

- **Create a department:** click **Create Project** and enter its name.
- **Set a budget:** click "Budget" and enter a monthly amount and warning percentage.
- **Suspend calls:** everyone and every key in the department stops immediately. Keys are not deleted and work again after you resume.
- **Archive or delete:** archive departments you no longer use; you can activate them again later. **Deleting cannot be undone, so take care.**

#### Channels

**What it is for:** a channel is the company's "line" to an AI provider. If the line goes down, employees may be unable to use AI.

**How to use it:**

1. Click **Add Channel**, choose the provider, enter a name and the key the provider gave you, and select the models to use.
2. Click **Test** to confirm it answers.
3. Enter prices under **Model Price**. **Usage without a price is not counted in costs or budgets.**
4. Check that the channel is enabled.

Keep an eye on its health status. Where possible, connect more than one channel for the same model as a backup.

#### Models

**What it is for:** deciding which AI models the company offers and which channels supply them. Think of models as dishes on a menu and channels as the suppliers.

**How to use it:** click **Add Model**, then use **Manage Association** to choose its channels. With several channels, a lower "Priority" number is used first. Finally, check that the model is enabled.

#### Prompt Protection

**What it is for:** keeping sensitive information from reaching outside AI services. Content is checked before it is sent, and a match is handled in one of two ways:

- **Mask:** replace the sensitive part, then send the rest.
- **Reject:** block it and send nothing.

**How to use it:** click **Create Rule**, enter what to look for and how to handle it, try it in "Test Preview", then save and enable it. Rules use a special notation, so ask a technical colleague for help. With no rules, nothing is checked.

#### Users

**What it is for:** managing every account in the company, not just one department.

The "…" menu beside each person lets you reset their password, add them to another department or deactivate the account. When someone leaves, deactivate the account: they cannot sign in, but their history is kept.

#### Roles

Works like Roles inside a department, but the permissions apply across the company. Assign these only to people who really need to manage the whole company.

#### For platform admins only

These are usually visible only to platform admins and are best left to technical staff:

| Menu | What it does | Keep in mind |
|------|------|------|
| Companies | Create, suspend or restore companies, and invite each company's first admin | Suspending a company stops everyone in it from signing in and disables its keys |
| Data Storages | Choose where the content of usage records is kept | Plan this before you start and avoid casual changes |
| System Settings | General options, access security, system name and logo, and version information | Before restricting access, make sure you will not block your own people |
| Request Handling | How to retry when an AI service fails, and what counts as high consumption | Too many retries make people wait longer |
| Integrations | Send notifications to other systems, plus settings for Claude Code and Codex | Try the affected tool after a change |
| Storage & Operations | How records are kept, troubleshooting and backups | Back up regularly and before major changes |

### "Plugins" area: extra features

**Manage plugins** is where extra features are added, enabled, disabled or deleted, usually by a platform admin. Install only plugins from sources you trust. Some plugins add their own menus on the left; ask your administrator what they do.

## Troubleshooting

| Problem | What to do |
|------|------|
| Forgot your password | Ask an administrator to reset it |
| Suddenly cannot sign in | Check your email and password, then ask an administrator whether your account is deactivated |
| Told you are over budget | Wait until next month, or ask your department admin to raise your budget |
| Told use is suspended | Ask your department admin if it is just you, or a company admin if it is the whole department |
| No models to choose from | Check that the right department is selected, then contact an administrator |
| Cannot see a menu | Check whether you hid it in the menu settings. If not, you may lack permission; ask your department admin |
| AI never answers | Check your network, refresh the page and try again |

Still stuck? Send an administrator **the time it happened, what you were doing, and a screenshot**. Hide any keys first.
