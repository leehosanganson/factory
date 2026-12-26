Feature: Plan the work ahead
  Dates, goals and work that repeats are in the same place as the work itself.

  Background:
    Given a Factory that is ready for work
    And I am signed in
    And the project "Garden"

  Scenario: Put an event and a deadline on the calendar
    Given the ticket "Buy paint" is due today
    When I open the Calendar
    And I add the event "Garden fair" for today
    Then the Calendar shows "Garden fair" and "Buy paint" today

  Scenario: Reach a goal ticket by ticket
    When I set the goal "A garden in May" for "Garden"
    And I write the ticket "Buy seeds" for the goal "A garden in May"
    Then the goal "A garden in May" is at "0 of 1 done"
    When I complete the ticket "Buy seeds"
    Then the goal "A garden in May" is at "1 of 1 done"

  Scenario: Give a teammate the same work every weekday
    Given "Sam" is on the team
    When I schedule "Water the plants" for "Sam" every weekday at 9:00
    Then I read "It runs every weekday at 9:00 AM."
    When I run "Water the plants" now
    Then "Sam" finds "Assigned to you: Water the plants" in the Inbox
