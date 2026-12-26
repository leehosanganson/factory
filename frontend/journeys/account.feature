Feature: Keep my account safe
  A Factory holds a team's work, so signing in is something a person can make stronger.

  Background:
    Given a Factory that is ready for work
    And I am signed in

  Scenario: Change my password
    When I change my password to "an-even-longer-password"
    And I sign out
    Then I cannot sign in with my old password
    When I sign in with the password "an-even-longer-password"
    Then I am in again

  Scenario: Ask for a code from my phone at every sign-in
    When I turn on two-step sign-in
    And I sign out
    And I sign in with my password
    Then Factory asks for a code
    When I enter the code from my phone
    Then I am in again

  Scenario: Get in without my phone
    Given I turn on two-step sign-in
    When I sign out
    And I sign in with my password
    Then Factory asks for a code
    When I enter one of my recovery codes
    Then I am in again

  Scenario: Change the name that my team sees
    Given "Sam" is on the team
    When I change my name to "Priya"
    Then "Sam" sees "Priya" in the team
