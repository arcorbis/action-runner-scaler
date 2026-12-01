# action-runner-scaler

A Go program that listens to GitHub for waiting jobs and starts one ephemeral runner per job, on Podman containers or on macOS. It uses nothing while no job waits. Each runner gets a unique name and the labels of its size class. The repository is public: it holds no host data.
