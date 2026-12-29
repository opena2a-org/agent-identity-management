# SDK Quickstart

**Time: 2 minutes** | **Difficulty: Beginner**

Secure your first AI agent with 3 lines of Python code. No configuration needed.

## Prerequisites

- AIM running at http://localhost:3000 (see [Installation](../guides/INSTALLATION.md))
- Python 3.8+

---

## Fastest Way: Run the Demo Agent (60 seconds!)

After downloading the SDK, you can see AIM in action immediately:

```bash
# Download the SDK from the AIM dashboard: Developers → SDK & docs (/dashboard/sdk), "Download Python SDK"
# Extract the newest aim-sdk-python-v*.zip in ~/Downloads (an earlier download can still be there) and install it
cd ~/projects  # or wherever you keep projects
unzip "$(ls -t ~/Downloads/aim-sdk-python-v*.zip | head -n 1)"
cd aim-sdk-python
pip install -e .

# Run the interactive demo
python demo_agent.py
```

Open your [AIM Dashboard](http://localhost:3000/dashboard/agents) side-by-side and watch it update in real-time as you trigger actions!

The demo includes weather checks, product searches, user lookups, notifications, and refunds - each with different risk levels so you can see how AIM monitors them.

---

## Step 1: Install the SDK (30 seconds)

The SDK is published on PyPI as `aim-sdk`. Install it and sign in to your AIM instance:

```bash
pip install aim-sdk
aim-sdk login --url http://localhost:8080
```

`aim-sdk login` prints a code; approve it on your dashboard's `/device` page. aim-sdk 2.0.3 and earlier saves its credentials to `~/.aim/`; aim-sdk 3.0.0 and later keeps them in the system key store where one works, with references in `~/.aim/`.

**Or download a pre-configured SDK.** The dashboard can also give you the SDK as a ZIP with your personal credentials embedded, so you skip `aim-sdk login`:

1. Login to AIM at http://localhost:3000
2. Go to **Developers → SDK & docs** (`/dashboard/sdk`)
3. Click "Download Python SDK"
4. Extract the downloaded `aim-sdk-python-v<version>.zip` to your projects folder; it unpacks into an `aim-sdk-python` folder:

```bash
cd ~/projects  # or ~/dev, ~/Desktop, etc.
# The newest aim-sdk-python-v*.zip in ~/Downloads (an earlier download can still be there)
unzip "$(ls -t ~/Downloads/aim-sdk-python-v*.zip | head -n 1)"
cd aim-sdk-python
pip install -e .
```

---

## Step 2: Register Your Agent (1 Line)

Create a new Python file (in the extracted SDK folder, if you downloaded the ZIP):

```python
from aim_sdk import secure
import langchain  # SDK auto-detects your framework!

# This single line:
# - Auto-detects agent type from imports (langchain, crewai, anthropic, openai, etc.)
# - Registers your agent with AIM
# - Generates Ed25519 cryptographic keys
# - Stores credentials securely
# - Detects capabilities automatically
agent = secure("my-first-agent")  # Auto-detected as "langchain" agent
```

The SDK automatically detects your agent type based on imported packages:
- **Frameworks**: LangChain, CrewAI, AutoGen, LlamaIndex, etc.
- **LLM Providers**: Claude, GPT, Gemini, Mistral, etc.

Or specify explicitly:
```python
from aim_sdk import secure, AgentType
agent = secure("my-agent", agent_type=AgentType.CREWAI)
```

Run it:

```bash
python my_agent.py
```

Check the [Agents page](http://localhost:3000/dashboard/agents) to see your agent!

---

## Step 3: Secure Your Actions

Add decorators to track and verify every action your agent takes:

```python
from aim_sdk import secure

agent = secure("my-first-agent")

# Low-risk action: Track and log
@agent.perform_action(risk_level="low")
def fetch_weather(city):
    """Every call is verified, logged, and monitored"""
    return f"Weather in {city}: Sunny, 72°F"

# High-risk action: Requires higher trust score
@agent.perform_action(risk_level="high")
def send_email(to, subject, body):
    """High-risk actions are flagged and closely monitored"""
    print(f"Sending email to {to}: {subject}")
    return True

# Critical action: Requires admin approval
@agent.require_approval(risk_level="critical")
def delete_database(db_name):
    """This will PAUSE until an admin approves!"""
    print(f"Deleting database: {db_name}")
    return True

# Use your functions normally
result = fetch_weather("San Francisco")
print(result)

# This will send and be logged
send_email("user@example.com", "Hello", "Test message")

# This will WAIT for admin approval before executing
# delete_database("production")  # Uncomment to test
```

---

## Step 4: View Activity in Dashboard

Open AIM at http://localhost:3000 and check:

- **Agents** → See your registered agent with trust score
- **Activity** → View all tracked actions with timestamps
- **Audit Logs** → Complete audit trail for compliance

---

## Complete Working Example

Copy this entire file to get started immediately:

```python
"""
AIM SDK Quick Start Example
Run this file after downloading the SDK from your AIM dashboard.
"""
from aim_sdk import secure

# Initialize your secure agent
agent = secure("weather-bot")

# Define secured actions
@agent.perform_action(risk_level="low")
def get_weather(city: str) -> dict:
    """Fetch weather data - low risk, just tracking"""
    return {
        "city": city,
        "temperature": 72,
        "condition": "Sunny"
    }

@agent.perform_action(risk_level="medium", resource="database:read")
def get_user_preferences(user_id: str) -> dict:
    """Read user data - medium risk, monitored for anomalies"""
    return {
        "user_id": user_id,
        "preferred_unit": "fahrenheit",
        "notifications": True
    }

@agent.perform_action(risk_level="high", resource="notification:send")
def send_weather_alert(user_id: str, message: str) -> bool:
    """Send notifications - high risk, requires good trust score"""
    print(f"Sending to {user_id}: {message}")
    return True

# Main execution
if __name__ == "__main__":
    print("Weather Bot starting...")

    # These actions are all verified and logged
    weather = get_weather("San Francisco")
    print(f"Weather: {weather}")

    prefs = get_user_preferences("user_123")
    print(f"User preferences: {prefs}")

    send_weather_alert("user_123", f"It's {weather['temperature']}F in {weather['city']}!")

    print("All actions completed and logged to AIM!")
```

---

## What's Next?

- **[Register MCP Servers](./mcp-registration.md)** - Connect your agent to MCP servers
- **[Understanding Trust Scores](../quick-start.md#step-5-see-it-work-instant-feedback)** - Learn how AIM evaluates agent trustworthiness
- **[Security Policies](../guides/SECURITY.md)** - Configure automated security rules

---

<div align="center">

[← Back to Tutorials](./README.md) | [API Quickstart →](./api-quickstart.md)

</div>
