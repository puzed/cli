// Generates the typed API client: one method per operation the CLI uses and a Go type for every
// schema those operations reach.
//
//   node tools/gen-client.mjs                       regenerate from api/openapi.json
//   node tools/gen-client.mjs <openapi.json | url>  refresh api/openapi.json first, e.g. from
//                                                   https://<your Puzed Platform>/openapi.json
//   node tools/gen-client.mjs --check               fail when the committed client is stale
//
// api/openapi.json holds only what the CLI uses of the platform's API.
import { readFile, writeFile } from "node:fs/promises";
import { resolve } from "node:path";
import { spawnSync } from "node:child_process";

const root = resolve(import.meta.dirname, "..");
const openapiPath = resolve(root, "api/openapi.json");
const outPath = resolve(root, "internal/apiclient/zz_generated.go");

// The operations the CLI calls. A command that needs another one adds its operationId here.
const operations = [
  "get-me",
  "list-workers",
  "list-kubernetes-clusters",
  "list-kubernetes-nodes",
  "create-kubernetes-kubeconfig",
  "get-private-network",
  "create-private-network-member",
  "delete-private-network-member",
  "get-private-network-device-config",
];

const initialisms = new Set([
  "api",
  "cidr",
  "cpu",
  "dns",
  "gpu",
  "http",
  "https",
  "id",
  "ip",
  "ipv4",
  "ipv6",
  "json",
  "oidc",
  "pci",
  "ssh",
  "tls",
  "ttl",
  "uefi",
  "uri",
  "url",
  "uuid",
  "vm",
]);

function goName(raw) {
  return raw
    .split(/[^A-Za-z0-9]+/)
    .filter(Boolean)
    .map((part) =>
      initialisms.has(part.toLowerCase())
        ? part.toUpperCase()
        : part[0].toUpperCase() + part.slice(1),
    )
    .join("");
}

function refName(ref) {
  const prefix = "#/components/schemas/";
  if (!ref.startsWith(prefix)) {
    throw new Error(`unsupported $ref ${ref}`);
  }
  return ref.slice(prefix.length);
}

function typesOf(schema) {
  if (Array.isArray(schema.type)) {
    return schema.type;
  }
  return schema.type ? [schema.type] : [];
}

function generate(doc) {
  const schemas = doc.components?.schemas ?? {};
  const emitted = new Map();
  const queue = [];

  function want(name) {
    if (!schemas[name]) {
      throw new Error(`schema ${name} is not in the OpenAPI document`);
    }
    if (!emitted.has(name)) {
      emitted.set(name, null);
      queue.push(name);
    }
    return goName(name);
  }

  // goType maps a schema to a Go type, queueing referenced component schemas.
  function goType(schema, context) {
    if (!schema || Object.keys(schema).length === 0) {
      return "json.RawMessage";
    }
    if (schema.$ref) {
      return want(refName(schema.$ref));
    }
    if (schema.oneOf || schema.anyOf || schema.allOf) {
      return "json.RawMessage";
    }
    const types = typesOf(schema).filter((type) => type !== "null");
    if (types.length !== 1) {
      return "json.RawMessage";
    }
    switch (types[0]) {
      case "string":
        return "string";
      case "integer":
        return "int64";
      case "number":
        return "float64";
      case "boolean":
        return "bool";
      case "array":
        return `[]${goType(schema.items ?? {}, context)}`;
      case "object":
        if (schema.properties && Object.keys(schema.properties).length > 0) {
          throw new Error(`${context}: inline object schemas are not supported; give it a name`);
        }
        if (schema.additionalProperties && typeof schema.additionalProperties === "object") {
          return `map[string]${goType(schema.additionalProperties, context)}`;
        }
        return "map[string]json.RawMessage";
      default:
        return "json.RawMessage";
    }
  }

  function nillable(type) {
    return (
      type.startsWith("[]") ||
      type.startsWith("map[") ||
      type === "json.RawMessage" ||
      type.startsWith("*")
    );
  }

  function emitStruct(name) {
    const schema = schemas[name];
    const required = new Set(schema.required ?? []);
    const lines = [];
    if (schema.description) {
      lines.push(`// ${goName(name)}: ${schema.description.split("\n")[0]}`);
    } else {
      lines.push(`// ${goName(name)} is the ${name} schema.`);
    }
    if (typesOf(schema).filter((type) => type !== "null")[0] !== "object" || !schema.properties) {
      lines.push(`type ${goName(name)} = ${goType({ ...schema, description: undefined }, name)}`);
      return lines.join("\n");
    }
    lines.push(`type ${goName(name)} struct {`);
    for (const key of Object.keys(schema.properties).sort()) {
      if (key === "$schema") {
        continue;
      }
      const property = schema.properties[key];
      let type = goType(property, `${name}.${key}`);
      const nullable = typesOf(property).includes("null");
      let tag = key;
      if (!required.has(key)) {
        if (!nillable(type)) {
          type = `*${type}`;
        }
        tag += ",omitempty";
      } else if (nullable && !nillable(type)) {
        type = `*${type}`;
      }
      lines.push(`\t${goName(key)} ${type} \`json:"${tag}"\``);
    }
    lines.push("}");
    return lines.join("\n");
  }

  const methods = [];
  const paramTypes = [];
  const found = new Set();
  for (const [path, item] of Object.entries(doc.paths ?? {}).sort(([a], [b]) =>
    a.localeCompare(b),
  )) {
    for (const [method, operation] of Object.entries(item)) {
      if (!operations.includes(operation?.operationId)) {
        continue;
      }
      found.add(operation.operationId);
      methods.push({ path, method: method.toUpperCase(), operation });
    }
  }
  const missing = operations.filter((id) => !found.has(id));
  if (missing.length > 0) {
    throw new Error(`operations not in the OpenAPI document: ${missing.join(", ")}`);
  }
  methods.sort(
    (a, b) =>
      operations.indexOf(a.operation.operationId) - operations.indexOf(b.operation.operationId),
  );

  const methodSources = methods.map(({ path, method, operation }) => {
    const name = goName(operation.operationId);
    const pathParams = (operation.parameters ?? []).filter((p) => p.in === "path");
    const queryParams = (operation.parameters ?? []).filter((p) => p.in === "query");
    const args = ["ctx context.Context"];
    for (const param of pathParams) {
      args.push(`${lowerFirst(goName(param.name))} string`);
    }
    const body = [];
    if (queryParams.length > 0) {
      const paramsType = `${name}Params`;
      const fields = [`// ${paramsType} holds the query parameters of ${operation.operationId}.`];
      fields.push(`type ${paramsType} struct {`);
      body.push("query := url.Values{}");
      for (const param of queryParams) {
        const field = goName(param.name);
        const type = goType(param.schema ?? {}, `${operation.operationId}.${param.name}`);
        switch (type) {
          case "string":
            fields.push(`\t${field} string`);
            body.push(
              `if params.${field} != "" {`,
              `query.Set("${param.name}", params.${field})`,
              "}",
            );
            break;
          case "int64":
            fields.push(`\t${field} int64`);
            body.push(
              `if params.${field} != 0 {`,
              `query.Set("${param.name}", strconv.FormatInt(params.${field}, 10))`,
              "}",
            );
            break;
          case "bool":
            fields.push(`\t${field} *bool`);
            body.push(
              `if params.${field} != nil {`,
              `query.Set("${param.name}", strconv.FormatBool(*params.${field}))`,
              "}",
            );
            break;
          default:
            throw new Error(`${operation.operationId}: unsupported query parameter ${param.name}`);
        }
      }
      fields.push("}");
      paramTypes.push(fields.join("\n"));
      args.push(`params ${paramsType}`);
    }
    let requestBody = "nil";
    const requestSchema = operation.requestBody?.content?.["application/json"]?.schema;
    if (requestSchema) {
      args.push(`body ${goType(requestSchema, `${operation.operationId} request`)}`);
      requestBody = "body";
    }
    const success = Object.keys(operation.responses ?? {}).find((code) => /^2\d\d$/.test(code));
    const responseSchema = operation.responses?.[success]?.content?.["application/json"]?.schema;
    const responseType = responseSchema
      ? goType(responseSchema, `${operation.operationId} response`)
      : "";

    let pathExpr = JSON.stringify(path);
    for (const param of pathParams) {
      pathExpr = pathExpr.replace(
        `{${param.name}}`,
        `" + url.PathEscape(${lowerFirst(goName(param.name))}) + "`,
      );
    }
    pathExpr = pathExpr.replace(/ \+ ""$/, "");
    const query = queryParams.length > 0 ? "query" : "nil";
    const lines = [
      `// ${name} calls ${method} ${path} (${operation.operationId}): ${operation.summary ?? ""}`,
    ];
    if (responseType) {
      lines.push(`func (c *Client) ${name}(${args.join(", ")}) (*${responseType}, error) {`);
      lines.push(...body);
      lines.push(`var out ${responseType}`);
      lines.push(
        `if err := c.Do(ctx, http.Method${methodName(method)}, ${pathExpr}, ${query}, ${requestBody}, &out); err != nil {`,
        "return nil, err",
        "}",
        "return &out, nil",
        "}",
      );
    } else {
      lines.push(`func (c *Client) ${name}(${args.join(", ")}) error {`);
      lines.push(...body);
      lines.push(
        `return c.Do(ctx, http.Method${methodName(method)}, ${pathExpr}, ${query}, ${requestBody}, nil)`,
        "}",
      );
    }
    return lines.join("\n");
  });

  const structs = [];
  while (queue.length > 0) {
    const name = queue.shift();
    emitted.set(name, true);
    structs.push(emitStruct(name));
  }
  structs.sort((a, b) => typeNameOf(a).localeCompare(typeNameOf(b)));

  const body = [
    ...methodSources.flatMap((source) => [source, ""]),
    ...paramTypes.flatMap((source) => [source, ""]),
    ...structs.flatMap((source) => [source, ""]),
  ].join("\n");
  const imports = [
    ["context", /\bcontext\./],
    ["encoding/json", /\bjson\./],
    ["net/http", /\bhttp\./],
    ["net/url", /\burl\./],
    ["strconv", /\bstrconv\./],
  ]
    .filter(([, pattern]) => pattern.test(body))
    .map(([path]) => `\t"${path}"`);
  const source = [
    "// Code generated by tools/gen-client.mjs from api/openapi.json. DO NOT EDIT.",
    "",
    "package apiclient",
    "",
    "import (",
    ...imports,
    ")",
    "",
    body,
  ].join("\n");
  return source;
}

function typeNameOf(source) {
  return /\ntype (\w+)/.exec(source)?.[1] ?? "";
}

function lowerFirst(value) {
  return value === "ID" ? "id" : value[0].toLowerCase() + value.slice(1);
}

function methodName(method) {
  return method[0] + method.slice(1).toLowerCase();
}

function render(doc) {
  return gofmt(generate(doc));
}

function gofmt(source) {
  const result = spawnSync("gofmt", [], { input: source, encoding: "utf8" });
  if (result.status !== 0) {
    throw new Error(`gofmt failed: ${result.stderr}`);
  }
  return result.stdout;
}

// trim keeps the CLI's operations, their successful responses and the schemas those reach.
function trim(doc) {
  const paths = {};
  for (const [path, item] of Object.entries(doc.paths ?? {})) {
    for (const [method, operation] of Object.entries(item)) {
      if (!operations.includes(operation?.operationId)) {
        continue;
      }
      const { operationId, summary, parameters, requestBody, responses } = operation;
      const success = Object.entries(responses).filter(([code]) => /^2\d\d$/.test(code));
      paths[path] ??= {};
      paths[path][method] = {
        operationId,
        summary,
        parameters,
        requestBody,
        responses: Object.fromEntries(success),
      };
    }
  }
  const all = doc.components?.schemas ?? {};
  const schemas = {};
  const visit = (value) => {
    for (const [, name] of JSON.stringify(value).matchAll(/"#\/components\/schemas\/([^"]+)"/g)) {
      if (!schemas[name]) {
        schemas[name] = withoutProse(all[name]);
        visit(schemas[name]);
      }
    }
  };
  const kept = withoutProse(paths);
  visit(kept);
  const sorted = Object.fromEntries(Object.entries(schemas).sort(([a], [b]) => (a < b ? -1 : 1)));
  return {
    openapi: doc.openapi,
    info: { title: "Puzed Platform API (the part the puzed CLI uses)", version: "1" },
    paths: kept,
    components: { schemas: sorted },
  };
}

// withoutProse drops descriptions and examples, but not a property that has one of those names.
function withoutProse(value) {
  return JSON.parse(
    JSON.stringify(value, (key, entry) =>
      (key === "description" && typeof entry === "string") || key === "examples"
        ? undefined
        : entry,
    ),
  );
}

const source = process.argv[2];
if (source && source !== "--check") {
  const raw = /^https?:/.test(source)
    ? await (await fetch(source)).text()
    : await readFile(source, "utf8");
  await writeFile(openapiPath, `${JSON.stringify(trim(JSON.parse(raw)), null, 2)}\n`);
}
const generated = render(JSON.parse(await readFile(openapiPath, "utf8")));
if (source === "--check") {
  if (generated !== (await readFile(outPath, "utf8"))) {
    console.error("internal/apiclient/zz_generated.go is stale: run `make gen`");
    process.exit(1);
  }
} else {
  await writeFile(outPath, generated);
}
