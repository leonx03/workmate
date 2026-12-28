# Trial for #254: a holder for agents on Windows

Thrown away later. Nothing of this goes into main. It is a Go module of its own, so the build of Workmate does not see it.

- `holder/`: starts agents, keeps their pipes and job object, serves one app at a time over a named pipe.
- `app/`: a made-up app. It stores what it read together with how far it read.
- `agent/`: a made-up agent with numbered lines, questions and programs of its own.
- `wire/`: the frames between app and holder. `made.go` is only for the made-up app and agent.
- `trial/`: ends the app hard many times and counts.

`sh run.sh` runs everything in about a minute, in a temp folder of its own, and needs only Go on Windows and the modules of Workmate. It touches no real agent and no Workmate.

The pipe library brings 32 MB of memory that the holder does not need: its part for virtual machines (`hvsock.go`) pulls in `crypto/rand`. Without that file the holder is at 13 to 17 MB. A real one should leave it out.
