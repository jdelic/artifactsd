# Example Nomad job for artifactsd.
#
# Prerequisites:
#   1. Configure a host volume on every client that may run this job.
#      In the Nomad agent config (nomad.hcl or /etc/nomad.d/client.hcl):
#
#        client {
#          host_volume "artifactsd-data" {
#            path      = "/opt/artifactsd-data"
#            read_only = false
#          }
#        }
#
#      Create the directory and restart the client agent:
#        sudo mkdir -p /opt/artifactsd-data
#        sudo chown 65532:65532 /opt/artifactsd-data   # distroless nonroot uid/gid
#        sudo systemctl restart nomad
#
#   2. Ensure the Docker image is reachable from your clients:
#        docker pull registry.maurus.net/agent-tools/artifactsd:0.12.0
#
#   3. Store a random bootstrap token as a Nomad variable (Nomad 1.4+):
#        nomad var put nomad/jobs/artifactsd bootstrap_token="$(openssl rand -hex 32)"
#
#   4. Replace every "example.com" placeholder with real values.
#
# ─── IMPORTANT: count must remain 1 ────────────────────────────────────────
#   artifactsd uses in-process SQLite. Running more than one allocation would
#   cause concurrent writers to contend on the same database file — the second
#   writer will error-loop. Horizontal scaling is explicitly not a design goal.
#   For mass distribution, put a CDN or object-storage proxy in front.
# ────────────────────────────────────────────────────────────────────────────

job "artifactsd" {
  datacenters = ["dc1"]
  type        = "service"

  group "artifactsd" {
    # DO NOT raise count above 1 — see note above.
    count = 1

    volume "data" {
      type      = "host"
      source    = "artifactsd-data"
      read_only = false
    }

    network {
      port "http" {
        to           = 8080
        # static = 8080  # uncomment to pin the host port
      }
    }

    restart {
      attempts = 5
      delay    = "10s"
      interval = "2m"
      mode     = "delay"
    }

    task "artifactsd" {
      driver = "docker"

      config {
        # Pinned release; update tag and digest together:
        #   docker buildx imagetools inspect <image>:<tag>
        image = "registry.maurus.net/agent-tools/artifactsd:0.12.0@sha256:5a8c7e4389d849fea5f007ccec7a958ccc37cc919e116c0cdcbd54c2bf27c1cc"
        ports = ["http"]
      }

      volume_mount {
        volume      = "data"
        destination = "/data"
        read_only   = false
      }

      env {
        # Required: the public URL clients use to reach this server.
        ARTIFACTSD_BASE_URL = "https://artifacts.example.com"
        ARTIFACTSD_LISTEN   = ":8080"
        ARTIFACTSD_DATA_DIR = "/data"

        # TLS: set to "acme" and configure ARTIFACTSD_ACME_DOMAINS /
        # ARTIFACTSD_ACME_EMAIL if this allocation terminates TLS directly.
        # Leave "off" when a Nomad ingress gateway or external proxy handles it.
        ARTIFACTSD_TLS = "off"

        # Addresses of the proxy / ingress gateway in front of this task (CIDR
        # list). Only these peers may set X-Forwarded-For/-Host/-Proto.
        ARTIFACTSD_TRUSTED_PROXIES = "127.0.0.1/32"
      }

      # Bootstrap token: seeds the first admin-scoped API token on first boot,
      # from the Nomad variable created in prerequisite 3. The task waits until
      # the variable exists. Once you have created a real admin token, remove
      # this block and revoke the token named "bootstrap".
      template {
        destination = "secrets/bootstrap.env"
        env         = true
        data        = <<EOH
ARTIFACTSD_BOOTSTRAP_TOKEN={{ with nomadVar "nomad/jobs/artifactsd" }}{{ .bootstrap_token }}{{ end }}
EOH
      }

      resources {
        cpu    = 256  # MHz — increase if serving many concurrent downloads
        memory = 256  # MiB
      }

      service {
        name     = "artifactsd"
        port     = "http"
        provider = "consul"  # change to "nomad" if not using Consul

        tags = [
          "traefik.enable=true",
          "traefik.http.routers.artifactsd.rule=Host(`artifacts.example.com`)",
          "traefik.http.routers.artifactsd.tls=true",
          "traefik.http.routers.artifactsd.tls.certresolver=le",
        ]

        check {
          type     = "http"
          path     = "/healthz"
          interval = "30s"
          timeout  = "5s"
        }
      }
    }
  }
}
