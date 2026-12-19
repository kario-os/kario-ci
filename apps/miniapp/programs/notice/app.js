var NOTICE = [
  "# " + phone.t("Platform update notice"),
  "",
  phone.t("Starting this week, **mini-programs** can use *Markdown documents* rendered by the system, and Mermaid flowcharts are drawn by the system too:"),
  "",
  "```mermaid",
  "flowchart TD",
  "  A[" + phone.t("Scan") + "] --> B{" + phone.t("Merchant trusted?") + "}",
  "  B -->|" + phone.t("Yes") + "| C[" + phone.t("Secure page") + "]",
  "  B -->|" + phone.t("No") + "| D[" + phone.t("Warn") + "]",
  "```",
  "",
  "- " + phone.t("Headings, lists, quotes, `inline code`"),
  "- " + phone.t("Tables and code blocks"),
  "- " + phone.t("Links open from the menu, for example [platform architecture](%s) and [capability catalogue](%s)",
    "https://example.com/arch", "https://example.com/caps"),
  "",
  "> " + phone.t("Documents are drawn by the system: text in a terminal, typeset on production devices, and neither needs a browser."),
  "",
  "| " + phone.t("Renderer") + " | " + phone.t("Text") + " | " + phone.t("Images") + " |",
  "|---|---|---|",
  "| " + phone.t("Text mode") + " | " + phone.t("As is") + " | " + phone.t("Half-block pixels") + " |",
  "| " + phone.t("Pixel") + " | " + phone.t("Typeset") + " | " + phone.t("Original") + " |",
  "",
  "```js",
  "// " + phone.t("Code blocks are coloured by language"),
  "Page('index', { render() { return [ui.doc(NOTICE, 42)] } })",
  "```",
  "",
  phone.t("The instalment fee is %s, and compound interest is:", "$f = r \\times a$"),
  "",
  "$$A = P(1 + r/n)^{nt}$$",
].join("\n");

// One diagram of every kind the system draws, for developers (docs/34
// §12.1): each fits a bar phone's 32 columns in every language
// (shell/builtindocs_test.go), so labels stay short.
var KINDS = ["flowchart", "sequenceDiagram", "stateDiagram-v2", "classDiagram", "erDiagram", "gitGraph", "pie", "mindmap", "timeline"];

function kindAbout(kind) {
  switch (kind) {
    case "flowchart": return phone.t("Steps and the choices between them");
    case "sequenceDiagram": return phone.t("Who sends what to whom, in order");
    case "stateDiagram-v2": return phone.t("The states a thing goes through");
    case "classDiagram": return phone.t("Types, their fields and how they relate");
    case "erDiagram": return phone.t("Records, and how many of one belong to another");
    case "gitGraph": return phone.t("Versions on branches, and where they merge");
    case "pie": return phone.t("Shares of a whole, drawn as bars");
    case "mindmap": return phone.t("Ideas branching out of one");
  }
  return phone.t("Events in the order they happen");
}

function kindSource(kind) {
  switch (kind) {
    case "flowchart":
      return ["flowchart TD",
        "  A[" + phone.t("Open the app") + "] --> B{" + phone.t("Signed in?") + "}",
        "  B -->|" + phone.t("Yes") + "| C[" + phone.t("Home") + "]",
        "  B -->|" + phone.t("No") + "| D[" + phone.t("Sign in") + "]"];
    case "sequenceDiagram":
      return ["sequenceDiagram",
        "  participant P as " + phone.t("Mini-program"),
        "  participant S as " + phone.t("Server"),
        "  P->>S: " + phone.t("Place order"),
        "  S-->>P: " + phone.t("Order number"),
        "  P->>S: " + phone.t("Pay"),
        "  S-->>P: " + phone.t("Paid")];
    case "stateDiagram-v2":
      return ["stateDiagram-v2",
        "  state \"" + phone.t("Placed") + "\" as Placed",
        "  state \"" + phone.t("Paid") + "\" as Paid",
        "  state \"" + phone.t("Shipped") + "\" as Shipped",
        "  state \"" + phone.t("Cancelled") + "\" as Cancelled",
        "  [*] --> Placed",
        "  Placed --> Paid: " + phone.t("pay"),
        "  Placed --> Cancelled: " + phone.t("cancel"),
        "  Paid --> Shipped: " + phone.t("ship"),
        "  Shipped --> [*]"];
    case "classDiagram":
      return ["classDiagram",
        "  class Order[\"" + phone.t("Order") + "\"] {",
        "    +" + phone.t("amount"),
        "    +" + phone.t("pay") + "()",
        "  }",
        "  class Item[\"" + phone.t("Item") + "\"] {",
        "    +" + phone.t("name"),
        "    +" + phone.t("price"),
        "  }",
        "  Order \"1\" --> \"*\" Item : " + phone.t("contains")];
    case "erDiagram":
      return ["erDiagram",
        "  " + phone.t("Customer") + " ||--o{ " + phone.t("Order") + " : " + phone.t("places"),
        "  " + phone.t("Order") + " ||--|{ " + phone.t("Item") + " : " + phone.t("contains")];
    case "gitGraph":
      return ["gitGraph",
        "  commit id: \"1.0\"",
        "  branch beta",
        "  commit id: \"1.1-beta.1\"",
        "  checkout main",
        "  commit id: \"1.0.1\"",
        "  checkout beta",
        "  commit id: \"1.1-beta.2\"",
        "  checkout main",
        "  merge beta tag: \"1.1\""];
    case "pie":
      return ["pie title " + phone.t("Orders this week"),
        "  \"" + phone.t("Latte") + "\" : 42",
        "  \"" + phone.t("Tea") + "\" : 21",
        "  \"" + phone.t("Cake") + "\" : 9"];
    case "mindmap":
      return ["mindmap",
        "  root((" + phone.t("Docs") + "))",
        "    " + phone.t("Text"),
        "      Markdown",
        "      " + phone.t("Tables"),
        "    " + phone.t("Diagrams"),
        "      Mermaid",
        "    " + phone.t("Links"),
        "      " + phone.t("From the menu")];
  }
  return ["timeline",
    "  title " + phone.t("Release"),
    "  " + phone.t("Monday") + " : " + phone.t("Beta"),
    "  " + phone.t("Wednesday") + " : " + phone.t("%d%% of phones", 10),
    "  " + phone.t("Friday") + " : " + phone.t("Every phone")];
}

Page("index", {
  title: phone.t("Notice board"),
  actions: [ui.action("kinds", phone.t("Diagrams of every kind"), "d")],
  render: function () {
    return [ui.doc(NOTICE, "notice")];
  },
  onAction: function (e) {
    if (e.action === "kinds") {
      phone.navigateTo("kinds");
    } else if (e.action.indexOf("link:") === 0) {
      phone.toast(phone.t("Open link: %s", e.value));
    }
  },
});

Page("kinds", {
  title: phone.t("Diagrams of every kind"),
  render: function () {
    return KINDS.map(function (k) {
      return ui.item({ id: k, title: k, subtitle: kindAbout(k), actions: [ui.primary("open", phone.t("Open"))] });
    });
  },
  onAction: function (e) {
    phone.navigateTo("kind", { kind: e.node });
  },
});

// A kind's page is one document and nothing to focus, so it scrolls to
// the end and a wide source pans.
Page("kind", {
  onLoad: function (q) {
    this.title = q.kind;
    this.data.kind = q.kind;
  },
  render: function () {
    var src = kindSource(this.data.kind).join("\n");
    return [ui.doc(kindAbout(this.data.kind) + "\n\n```mermaid\n" + src + "\n```\n\n" + phone.t("Its source:") + "\n\n```\n" + src + "\n```", "kind")];
  },
});
