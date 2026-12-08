import { argv } from "node:process";
import {
  createDefaultTransport,
  createVersionServiceClient,
} from "../../api/gen/typescript/things/platform/v1/index.ts";

const baseUrl = argv[2] ?? "http://127.0.0.1:8000";
const client = createVersionServiceClient(createDefaultTransport({ baseUrl }));
const { version, commit } = await client.GetVersion({});
console.log(JSON.stringify({ version, commit }));
