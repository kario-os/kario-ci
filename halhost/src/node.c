#include "node.h"

#include <errno.h>
#include <fcntl.h>
#include <libgen.h>
#include <linux/android/binderfs.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/ioctl.h>
#include <sys/stat.h>
#include <unistd.h>

int node_make(const char *path)
{
	struct stat st;
	if (stat(path, &st) == 0)
		return 0;
	if (errno != ENOENT)
		return -1;
	char *dir_copy = strdup(path), *name_copy = strdup(path);
	if (!dir_copy || !name_copy) {
		free(dir_copy);
		free(name_copy);
		errno = ENOMEM;
		return -1;
	}
	char ctl_path[4096];
	snprintf(ctl_path, sizeof ctl_path, "%s/binder-control", dirname(dir_copy));
	struct binderfs_device dev;
	memset(&dev, 0, sizeof dev);
	snprintf(dev.name, sizeof dev.name, "%s", basename(name_copy));
	free(dir_copy);
	free(name_copy);
	int ctl = open(ctl_path, O_RDWR | O_CLOEXEC);
	if (ctl < 0)
		return -1;
	if (ioctl(ctl, BINDER_CTL_ADD, &dev) < 0 && errno != EEXIST) {
		int err = errno;
		close(ctl);
		errno = err;
		return -1;
	}
	close(ctl);
	return 0;
}

int node_give(const char *path, gid_t gid)
{
	if (chown(path, (uid_t)-1, gid) < 0 || chmod(path, 0660) < 0)
		return -1;
	return 0;
}
