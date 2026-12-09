# Check production imports. Tests may assemble a service with its data adapter.
index($1, prefix) == 1 && index($2, prefix) == 1 {
    split(substr($1, length(prefix) + 1), source, "/")
    split(substr($2, length(prefix) + 1), target, "/")

    if (source[1] == "modules" && target[1] == "kernel" && $2 != prefix "kernel/buildinfo" && $2 != prefix "kernel/module") {
        print "Module imports a private kernel package: " $1 " -> " $2 > "/dev/stderr"
        failed = 1
    }
    if (source[1] != "kernel" && source[1] != "modules") next
    if (source[1] != target[1] || source[2] != target[2]) next
    if (source[3] !~ /^(service|biz|data)$/ || source[3] == target[3]) next
    if (target[3] == "service" || target[3] == "data") {
        print "Invalid layer import: " $1 " -> " $2 > "/dev/stderr"
        failed = 1
    }
}
END { exit failed }
