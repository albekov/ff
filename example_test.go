package ff_test

import (
	"context"
	"fmt"
	"log"

	"github.com/albekov/ff"
)

func ExampleProbe() {
	info, err := ff.Probe(context.Background(), "in.mov")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(info.Format.Duration)
	if v := info.Video(); v != nil {
		fmt.Println(v.CodecName, v.Width, v.Height, v.FrameRate)
	}
}

func ExampleRun() {
	args := []string{"-y", "-i", "in.mov", "-c:v", "libx264", "-crf", "23", "out.mp4"}
	err := ff.Run(context.Background(), args, &ff.RunOptions{
		OnProgress: func(p ff.Progress) {
			fmt.Printf("%.1f%% at %.2fx, %s left\n", p.Percent, p.Speed, p.ETA)
		},
	})
	if err != nil {
		log.Fatal(err)
	}
}
