/* The HAL host's binder device on its binderfs. */
#ifndef HAL_NODE_H
#define HAL_NODE_H

#include <sys/types.h>

/* Makes path through the binder-control beside it when it is not there:
   0, or -1 with errno. */
int node_make(const char *path);
/* Gives path to gid, to read and write (0660): binderfs makes its nodes
   root's and 0600, takes no owner or mode at the mount, and tells udev
   nothing of them. 0, or -1 with errno. */
int node_give(const char *path, gid_t gid);

#endif
