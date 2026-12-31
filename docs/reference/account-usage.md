# Account usage

> Status: Current reference

[Settings → Accounts](settings.md#account-usage), the Errand icon and
[`accounts.usage`](control-contract.md) read the same `accounting.PlanUsage`.
The saved credential slot owns the reading. No UI or control command keeps a
separate service cache. Replacing the connection or credentials retires that
slot. A reading is not a forecast or a local estimate of the next bill.

## What the numbers mean

`read_at` is the observation time. `windows` and each named limit use the
percentage **used**; the bar shows what is **left**. `meters` keeps different
pools separate. An amount is a decimal string in `unit`; `used`, `remaining`,
`limit`, `used_percent`, `period`, `resets_at` and `state` are optional.
A missing value is unknown, not zero. Do not add a key limit to an account
balance or add a session cost to provider spending. A partial response can
have a `notice`. For example, an organization may allow a key to see its
own limit but not the account's credits.

## Supported reads

- **ChatGPT sign-in:** [Codex plan usage](settings.md#chatgpt-accounts),
  including plan name, main and additional windows, spend limits, credits
  and available resets. Only Settings asks for the list of reset offers.
- **OpenRouter:** [current key](https://openrouter.ai/docs/api/api-reference/api-keys/get-current-api-key)
  and [credits](https://openrouter.ai/docs/api/api-reference/credits/get-remaining-credits)
  on the account's own `/api/v1` base. Key usage is lifetime spending, not
  necessarily this period's spending. Each reported budget has its own scope,
  period and reset. The account balance is total credits minus total usage.
  Active grants and daily free-model requests stay separate. Money amounts
  are USD. Organization accounts
  can restrict the credits read to keys created by an administrator.
- **DeepSeek:** [user balance](https://api-docs.deepseek.com/api/get-user-balance/)
  at `/user/balance`. Keep the total in each reported currency separate.
- **Moonshot / Kimi:** a Custom account at [api.moonshot.ai](https://platform.kimi.ai/docs/api/balance)
  reports USD; [api.moonshot.cn](https://platform.kimi.com/docs/api/balance)
  reports CNY. `/v1/users/me/balance` includes vouchers in the available
  balance. These API accounts are not the Kimi Code program's subscription.
- **Ollama Cloud:** [balance](https://docs.ollama.com/api/balance) and
  [24-hour spending](https://docs.ollama.com/api/cloud-usage). Included and
  purchased USD are separate. Older plans report session and weekly windows.
  Reads are at least one minute apart per saved account as Ollama recommends.
- **MiniMax:** an [M Plan key](https://platform.minimax.io/docs/m-plan/usage-rules)
  reports five-hour and weekly percentages and UTC reset times. The pay-as-you-go
  [balance API](https://platform.minimax.io/docs/api-reference/admin/overview)
  requires a separate Admin Key, not the inference key.
- **Agent programs:** the [pinned ACP protocol](acp.md) can supply quota pools
  on a live connection. The most recently attached session reports its own
  context, token counts and cumulative cost in the program's unit. Account
  quota is distinct from session use. A task plan is not a subscription.
  No program is installed, opened or prompted for this read.

## No documented balance read with this connection

The following services did not document a balance or usage endpoint available
with the saved inference connection in this review. A billing portal, an
admin credential and an inference response header are not interchangeable.

- [OpenAI](https://platform.openai.com/docs/api-reference/usage) (both API
  formats), [Anthropic](https://platform.claude.com/docs/en/manage-claude/usage-cost-api),
  [Mistral](https://docs.mistral.ai/admin/admin-api/usage-metrics) and
  [xAI](https://docs.grok.com/developers/rest-api-reference/management/billing)
  document organization or management APIs. Crude does not request admin
  credentials or send inference keys to another management host.
- [Gemini](https://ai.google.dev/gemini-api/docs/rate-limits) reports project
  limits in AI Studio. [Alibaba Cloud](https://www.alibabacloud.com/help/en/user-center/developer-reference/api-bssopenapi-2017-12-14-queryaccountbalance)
  uses a separate cloud billing API, not a DashScope key.
- See [Groq limits](https://console.groq.com/docs/rate-limits),
  [Z.AI usage](https://docs.z.ai/devpack/usage-policy) and the
  [Xiaomi MiMo console](https://platform.xiaomimimo.com/console/balance).
  Crude does not call private dashboard routes or make a model request to
  obtain rate-limit headers.
- Local Ollama, MCP-driven accounts and unrecognized custom bases have no
  automatic billing endpoint. Program accounts, including Kimi Code, use
  only the data the program reports.

## Transport and refresh

`agent/provider/plan_endpoints.json` matches exact API bases, not provider
names. Paths never change the origin. The account client supplies its own
credentials and [workspace network route](network.md); redirects are refused.
Each refresh makes one attempt per documented resource. A failed secondary
request does not erase primary data. No automatic retries or inference slots.

With the logos at the right edge every account there checks every five minutes,
because each logo shows what is left of its own plan. Without them only the
selected star account does. Menu and explicit agent
reads reuse results for 30 seconds; Settings uses a five-second floor. A
reported reset or expiry can bring the next read forward to that floor.
Service-specific minimums and rate-limit cooldowns still apply. Opening the
menu or explicitly reading all accounts reads at most two at a time. Turning
**Plan usage** off disables this polling and the reads of the Errand menu. Opening one
account or calling `accounts.usage` explicitly does not turn polling back on.
