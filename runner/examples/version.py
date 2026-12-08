"""Call the generated Python client with the local gRPC address as the argument."""

import json
import sys

import grpc

from things.platform.v1 import version_pb2, version_pb2_grpc


address = sys.argv[1] if len(sys.argv) > 1 else "127.0.0.1:9000"
with grpc.insecure_channel(address) as channel:
    client = version_pb2_grpc.VersionServiceStub(channel)
    reply = client.GetVersion(version_pb2.GetVersionRequest(), timeout=10, wait_for_ready=True)
    print(json.dumps({"version": reply.version, "commit": reply.commit}))
