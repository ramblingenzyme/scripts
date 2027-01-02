// An OBS plugin that reports and stops the stream over $XDG_RUNTIME_DIR/obs-control.sock. Each
// connection sends one line and gets one back:
//   status   live or off
//   stop     stopping; ask for status to see when it has
#define _GNU_SOURCE // accept4
#include <errno.h>
#include <pthread.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/socket.h>
#include <sys/time.h>
#include <sys/un.h>
#include <unistd.h>

#include <obs-frontend-api.h>
#include <obs-module.h>

OBS_DECLARE_MODULE()

static int listener = -1;
static pthread_t server;

static const char *run(const char *command)
{
	if (strcmp(command, "status") == 0)
		return obs_frontend_streaming_active() ? "live\n" : "off\n";
	if (strcmp(command, "stop") == 0) {
		obs_frontend_streaming_stop();
		return "stopping\n";
	}
	return "unknown command\n";
}

static void answer(int client)
{
	// Clients are served one at a time, so a silent one mustn't keep a stop waiting.
	struct timeval timeout = {.tv_sec = 1};
	setsockopt(client, SOL_SOCKET, SO_RCVTIMEO, &timeout, sizeof timeout);

	char command[16];
	ssize_t length = recv(client, command, sizeof command - 1, 0);
	if (length <= 0)
		return;
	command[length] = '\0';
	command[strcspn(command, "\n")] = '\0';

	const char *reply = run(command);
	// Without MSG_NOSIGNAL, a client that hung up would take OBS down with SIGPIPE.
	send(client, reply, strlen(reply), MSG_NOSIGNAL);
}

static void *serve(void *unused)
{
	(void)unused;
	for (;;) {
		int client = accept4(listener, NULL, NULL, SOCK_CLOEXEC);
		if (client >= 0) {
			answer(client);
			close(client);
		} else if (errno != EINTR && errno != ECONNABORTED) {
			return NULL;
		}
	}
}

static bool start(void)
{
	const char *runtime_dir = getenv("XDG_RUNTIME_DIR");
	struct sockaddr_un address = {.sun_family = AF_UNIX};
	int length = snprintf(address.sun_path, sizeof address.sun_path, "%s/obs-control.sock",
			      runtime_dir ? runtime_dir : "/tmp");
	if (length >= (int)sizeof address.sun_path) {
		errno = ENAMETOOLONG;
		return false;
	}
	unlink(address.sun_path); // a killed OBS leaves its socket behind

	listener = socket(AF_UNIX, SOCK_STREAM | SOCK_CLOEXEC, 0);
	if (listener < 0)
		return false;
	if (bind(listener, (struct sockaddr *)&address, sizeof address) == 0 && listen(listener, 4) == 0) {
		errno = pthread_create(&server, NULL, serve, NULL);
		if (errno == 0)
			return true;
	}
	int reason = errno;
	close(listener);
	errno = reason;
	return false;
}

// Stops at the exit event, not at unload: by then OBS has torn down what the status call reads.
static void stop_on_exit(enum obs_frontend_event event, void *unused)
{
	(void)unused;
	if (event != OBS_FRONTEND_EVENT_EXIT)
		return;
	shutdown(listener, SHUT_RDWR); // wakes accept
	pthread_join(server, NULL);
	close(listener);
}

bool obs_module_load(void)
{
	if (!start()) {
		blog(LOG_ERROR, "[obs-control] no socket: %s", strerror(errno));
		return false;
	}
	obs_frontend_add_event_callback(stop_on_exit, NULL);
	return true;
}
