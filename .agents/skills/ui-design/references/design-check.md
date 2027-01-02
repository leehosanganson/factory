# Design check

Run this on every drawn screen before its issue is ready to build. For a small change with one picture, answer only the questions that fit. The checker is a person or agent that did not draw it and knows the feature only from the issue. Give them the issue, its pictures, a recording of today's screen from the newest `main`, and the open issues that change the same screen.

| Question | Wrong when |
| --- | --- |
| Does the draft start from today's app? | It leaves out a real button, line or header, or shows one that is gone |
| Is the way in shown? | The first picture is already inside the feature |
| Does each check of the user stories have a picture? | A promise stands only in the text, or a picture says something else |
| Is the hard case shown? | Only short names and success: no failure, no cancel, nothing empty or long |
| Is the state possible? | A result on a ticket nobody started, a face on a ticket without an assignee |
| What is pressed first? | Two solid blue buttons, or the next step is not the strongest one |
| Does it fit its neighbours? | Another open issue draws the same screen in another way |
| Do phone and iPad work? | Small targets, cut text, the main action below the first screen |
| Does it follow the newest decision? | A later comment of the owner changed the rule, and the picture stayed |

Answer as a comment in the issue, or for a small change in its ticket or pull request. Start with **Design check: ready** or **Design check: redraw**, then the commit or the links of the pictures, then each fault with its picture and what it should be. Mark a picture that no longer counts as replaced, in the issue's text. A changed picture needs a new check.

After the build, [Design compared](../../../../CONTRIBUTING.md#pull-requests) in the pull request uses the same pictures.
